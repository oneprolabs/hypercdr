package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gorilla/websocket"
	"hypercdr-platform/platform/backend/internal/protocol"
	"hypercdr-platform/platform/backend/internal/store"
	"sort"
	"strings"
	"time"
)

func (r *Router) waitForTaskSucceeded(ctx context.Context, taskID string, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		task, ok, err := r.store.GetTask(taskID)
		if err != nil {
			return err
		}
		if ok {
			switch strings.ToLower(task.Status) {
			case "succeeded", "completed", "success":
				return nil
			case "failed":
				message := task.ErrorMessage
				if message == "" {
					message = task.ErrorCode
				}
				if message == "" {
					message = "task failed"
				}
				return errors.New(message)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("timed out waiting for storage sync task to complete")
		case <-ticker.C:
		}
	}
}

func (r *Router) findTask(taskID string) (store.Task, bool, error) {
	tasks, err := r.store.ListTasks("")
	if err != nil {
		return store.Task{}, false, err
	}
	for _, task := range tasks {
		if task.ID == taskID {
			return task, true, nil
		}
	}
	return store.Task{}, false, nil
}

var errSyncWaiting = errors.New("waiting for cluster sync capacity or configuration")

func (r *Router) redispatchPendingSyncTasks(clusterID string, conn *websocket.Conn) {
	tasks, err := r.store.ListTasks(clusterID)
	if err != nil {
		return
	}
	sort.Slice(tasks, func(first, second int) bool {
		if tasks[first].CreatedAt.Equal(tasks[second].CreatedAt) {
			return tasks[first].ID < tasks[second].ID
		}
		return tasks[first].CreatedAt.Before(tasks[second].CreatedAt)
	})
	for _, task := range tasks {
		if task.Status != "queued" || !task.CompletedAt.IsZero() {
			continue
		}
		if task.Type == "velero-upgrade" && boolPayload(task.Payload, "syncSettingsApply") {
			if err := r.dispatchStoredTask(conn, task); err == nil {
				_, _, _ = r.store.UpdateTaskStatus(store.TaskStatusInput{TaskID: task.ID, Status: "dispatched"})
			}
			continue
		}
		if task.Type != "backup" && task.Type != "restore" && task.Type != "drill" && task.Type != "takeover" && task.Type != "storage-sync" && task.Type != "schedule-sync" {
			continue
		}
		admitted, err := r.store.AdmitSyncTask(task.ID, task.ClusterID, task.TenantID)
		if err != nil || !admitted {
			continue
		}
		if !r.resumeQueuedStoragePreflight(task) {
			if task.Type == "backup" {
				r.dispatchBackupTask(task)
			} else if err := r.dispatchStoredTask(conn, task); err == nil {
				_, _, _ = r.store.UpdateTaskStatus(store.TaskStatusInput{TaskID: task.ID, Status: "dispatched"})
			}
		}
	}
}

func (r *Router) redispatchPendingTasks(clusterID string, conn *websocket.Conn) {
	tasks, err := r.store.ListTasks(clusterID)
	if err != nil {
		r.logger.Error("failed to list tasks for redispatch", "cluster_id", clusterID, "error", err)
		return
	}
	sort.Slice(tasks, func(first, second int) bool {
		if tasks[first].CreatedAt.Equal(tasks[second].CreatedAt) {
			return tasks[first].ID < tasks[second].ID
		}
		return tasks[first].CreatedAt.Before(tasks[second].CreatedAt)
	})
	for _, task := range tasks {
		if r.backgroundContext().Err() != nil {
			return
		}
		if task.Type == "unregister" && boolPayload(task.Payload, "cleanupObjectStorage") && !boolPayload(task.Payload, "unregisterPreflightCompleted") && (task.Status == "queued" || task.Status == "dispatched" || task.Status == "running") {
			r.startUnregisterCleanup(task)
			continue
		}
		if task.Status != "queued" && task.Status != "dispatched" {
			continue
		}
		if task.Type == "backup" && task.Status == "queued" {
			admitted, err := r.store.AdmitSyncTask(task.ID, task.ClusterID, task.TenantID)
			if err != nil || !admitted {
				continue
			}
		}
		if task.Status == "queued" && r.resumeQueuedStoragePreflight(task) {
			continue
		}
		if err := r.dispatchStoredTask(conn, task); err != nil {
			if errors.Is(err, errSyncWaiting) {
				continue
			}
			r.logger.Error("failed to redispatch task", "cluster_id", clusterID, "task_id", task.ID, "error", err)
			_, _, _ = r.store.UpdateTaskStatus(store.TaskStatusInput{
				TaskID:       task.ID,
				Status:       "queued",
				Progress:     task.Progress,
				ErrorCode:    "REDISPATCH_FAILED",
				ErrorMessage: err.Error(),
			})
			continue
		}
		_, _, _ = r.store.UpdateTaskStatus(store.TaskStatusInput{
			TaskID:   task.ID,
			Status:   "dispatched",
			Progress: task.Progress,
		})
		_ = r.store.AddTaskEvent(store.TaskEventInput{
			TaskID:  task.ID,
			Level:   "info",
			Reason:  "redispatched",
			Message: "task redispatched after agent reconnect",
		})
	}
}

// A process can stop after a data task is saved but before its storage preflight
// completes. Reconstruct the dependency from persisted plan/restore-point data
// rather than blindly dispatching the data task after agent reconnect.
func (r *Router) resumeQueuedStoragePreflight(task store.Task) bool {
	var repositoryID, sourceClusterID string
	switch task.Type {
	case "backup":
		if task.ProtectionPlanID == "" {
			return false
		}
		plan, found, err := r.store.GetProtectionPlan(task.ProtectionPlanID)
		if err != nil || !found || plan.TenantID != task.TenantID {
			return true
		}
		repositoryID, sourceClusterID = plan.StorageRepoID, plan.SourceClusterID
	case "restore", "drill", "takeover":
		pointID := taskPayloadString(task.Payload, "restorePointId")
		if pointID != "" {
			point, found, err := r.store.GetRestorePoint(pointID)
			if err != nil || !found || point.TenantID != task.TenantID {
				return true
			}
			repositoryID, sourceClusterID = point.StorageRepoID, point.SourceClusterID
		}
		// Use the same ownership check even if the repository becomes ready
		// between the periodic scan and completion of the original preflight.
		r.startWorker(func() {
			r.dispatchRecoveryTaskAfterStorageSync(task, taskPayloadString(task.Payload, "storageRepo"), repositoryID, sourceClusterID)
		})
		return true
	default:
		return false
	}
	if repositoryID == "" {
		return false
	}
	name := taskPayloadString(task.Payload, "storageRepo")
	if r.isStorageAlreadySynced(task.ClusterID, name, repositoryID, sourceClusterID) {
		return false
	}
	r.startWorker(func() {
		r.dispatchBackupTaskAfterStorageSync(task, name, repositoryID, sourceClusterID)
	})
	return true
}

func (r *Router) dispatchStoredTask(conn *websocket.Conn, task store.Task) error {
	switch task.Type {
	case "backup", "restore", "drill", "takeover", "failback", "storage-sync", "schedule-sync":
		admitted, err := r.store.AdmitSyncTask(task.ID, task.ClusterID, task.TenantID)
		if err != nil {
			return err
		}
		if !admitted {
			return errSyncWaiting
		}
	}
	if task.Type == "unregister" && boolPayload(task.Payload, "cleanupObjectStorage") && !boolPayload(task.Payload, "unregisterPreflightCompleted") {
		return errors.New("unregister object-storage preflight is not complete")
	}
	dispatch, err := r.buildStoredTaskDispatch(task)
	if err != nil {
		return err
	}
	if dispatch.Payload.Restore != nil && dispatch.Payload.Restore.ConsistencyEvidence != nil {
		r.hub.mu.RLock()
		defer r.hub.mu.RUnlock()
		if r.hub.sessions[task.ClusterID] != conn || !r.hub.consistencyRestore[task.ClusterID] {
			return errors.New("consistency restore capability does not belong to the dispatch connection")
		}
		return r.writeAgentMessage(conn, dispatch)
	}
	if (dispatch.Payload.Backup != nil && dispatch.Payload.Backup.SnapshotStorage != nil) ||
		(dispatch.Payload.StorageValidation != nil && dispatch.Payload.StorageValidation.Selection != nil) {
		r.hub.mu.RLock()
		defer r.hub.mu.RUnlock()
		if r.hub.sessions[task.ClusterID] != conn || !r.hub.snapshotStorageSelection[task.ClusterID] {
			return errors.New("snapshot storage selection capability does not belong to the dispatch connection")
		}
		if validation := dispatch.Payload.StorageValidation; validation != nil && validation.Selection != nil &&
			((validation.Selection.ExistingTemporaryClass != "" && !r.hub.snapshotExistingStorage[task.ClusterID]) ||
				(validation.Selection.NewTemporaryClass != "" && !r.hub.snapshotNamedStorage[task.ClusterID]) ||
				((validation.Selection.TemplateStorageClass != "" || validation.Selection.DeleteStorageClass != "") && !r.hub.snapshotStorageTemplate[task.ClusterID])) {
			return errors.New("upgrade the cluster Agent to use an existing backup StorageClass")
		}
		return r.writeAgentMessage(conn, dispatch)
	}
	if dispatch.Payload.Backup != nil && dispatch.Payload.Backup.ConsistencyGroup != nil {
		r.hub.mu.RLock()
		defer r.hub.mu.RUnlock()
		profile := dispatch.Payload.Backup.ConsistencyGroup.ApplicationProfile
		if r.hub.sessions[task.ClusterID] != conn || !r.hub.consistency[task.ClusterID][profile] {
			return errors.New("application consistency capability does not belong to the dispatch connection")
		}
		return r.writeAgentMessage(conn, dispatch)
	}
	return r.writeAgentMessage(conn, dispatch)
}

func (r *Router) writeAgentMessage(conn *websocket.Conn, message any) error {
	r.taskDispatchMu.Lock()
	defer r.taskDispatchMu.Unlock()
	if err := conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	return conn.WriteJSON(message)
}

func (r *Router) dispatchControlPlaneHandover(ctx context.Context, clusterID, action, migrationID string, rollbackDeadline time.Time) error {
	if !supportedControlPlaneHandoverAction(action) {
		return errors.New("unsupported control-plane handover action")
	}
	if strings.TrimSpace(clusterID) == "" || strings.TrimSpace(migrationID) == "" {
		return errors.New("cluster ID and migration ID are required")
	}
	task, err := r.store.CreateTask(store.TaskInput{ClusterID: clusterID, Type: "control-plane-handover", Status: "queued", CommandID: store.NewPublicID(), Payload: map[string]any{"action": action, "migrationId": migrationID, "rollbackDeadline": rollbackDeadline.Format(time.RFC3339Nano)}})
	if err != nil {
		return err
	}
	conn, ok := r.hub.get(clusterID)
	if !ok {
		return errors.New("agent is not connected")
	}
	if err = r.dispatchStoredTask(conn, task); err != nil {
		return err
	}
	_, _, err = r.store.UpdateTaskStatus(store.TaskStatusInput{TaskID: task.ID, Status: "dispatched", Progress: 0})
	return err
}

func supportedControlPlaneHandoverAction(action string) bool {
	switch action {
	case "confirm", "commit", "rollback", "cleanup":
		return true
	default:
		return false
	}
}

func (r *Router) buildStoredTaskDispatch(task store.Task) (protocol.Message[protocol.TaskDispatchPayload], error) {
	var consistencyGroup *protocol.ConsistencyGroup
	snapshotSupported := false
	if task.Type == "backup" || task.Type == "schedule-sync" {
		if task.Payload["dataProtectionMode"] == "snapshot-crash-consistent" {
			snapshotSupported = r.snapshotBackupDispatchSupported(task)
		}
		if task.Payload["dataProtectionMode"] == "application-consistent" {
			var err error
			consistencyGroup, err = r.applicationConsistencyDispatchGroup(task)
			if err != nil {
				return protocol.Message[protocol.TaskDispatchPayload]{}, err
			}
		}
		if task.ProtectionPlanID != "" && r.store != nil {
			plan, found, err := r.store.GetProtectionPlan(task.ProtectionPlanID)
			if err != nil || !found || plan.TenantID != task.TenantID || plan.SourceClusterID != task.ClusterID {
				return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("protection plan unavailable in task tenant")
			}
			if consistencyGroup == nil && !snapshotSupported && (plan.DataProtection.Mode != "live-filesystem" || plan.DataProtection.Group != nil) {
				return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("persisted strict data protection requires coordinated dispatch; refusing legacy fallback")
			}
		}
		mode, hasMode := task.Payload["dataProtectionMode"]
		group, hasGroup := task.Payload["consistencyGroup"]
		if consistencyGroup == nil && !snapshotSupported && ((hasMode && mode != "" && mode != "live-filesystem") || (hasGroup && group != nil)) {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("strict data protection requires capability-gated coordinated dispatch; refusing legacy fallback")
		}
	}
	commandID := task.CommandID
	if commandID == "" {
		commandID = store.NewPublicID()
	}
	payload := protocol.TaskDispatchPayload{
		TaskID:    task.ID,
		CommandID: commandID,
		Type:      task.Type,
		Deadline:  time.Now().UTC().Add(30 * time.Minute),
	}
	switch task.Type {
	case "plan-capacity":
		if !r.hub.supportsCapacity(task.ClusterID) {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("agent does not support plan capacity collection")
		}
		command, err := capacityCommand(task.Payload)
		if err != nil {
			return protocol.Message[protocol.TaskDispatchPayload]{}, err
		}
		payload.PlanCapacity = &command
	case "storage-sync":
		repositoryID := stringPayload(task.Payload, "repositoryId")
		repo, ok, err := r.store.GetStorageRepository(repositoryID)
		if err != nil {
			return protocol.Message[protocol.TaskDispatchPayload]{}, err
		}
		if !ok {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("storage repository not found")
		}
		repo.Region = normalizedStorageRegion(repo.Type, repo.Region)
		name := stringPayload(task.Payload, "name")
		if name == "" {
			name = storageDomainBSLName(repo, stringPayload(task.Payload, "sourceClusterId"))
		}
		config := repo.Config
		if raw, ok := task.Payload["config"].(map[string]any); ok {
			config = raw
		}
		payload.Deadline = time.Now().UTC().Add(10 * time.Minute)
		payload.StorageSync = &protocol.StorageSyncCommand{
			RepositoryID: repo.ID,
			Name:         name,
			Type:         repo.Type,
			Endpoint:     repo.Endpoint,
			Bucket:       repo.Bucket,
			Region:       repo.Region,
			TLSEnabled:   repo.TLSEnabled,
			SecretRef:    repo.SecretRef,
			Credentials:  storageCredentials(repo),
			Config:       config,
		}
	case "schedule-sync":
		command, err := r.scheduleSyncCommandFromPayload(task.Payload)
		if err != nil {
			return protocol.Message[protocol.TaskDispatchPayload]{}, err
		}
		payload.ScheduleSync = command
	case "backup":
		sourceNamespace := stringPayload(task.Payload, "sourceNamespace")
		sourceNamespaces := stringSlicePayload(task.Payload, "sourceNamespaces")
		if len(sourceNamespaces) == 0 && sourceNamespace != "" {
			sourceNamespaces = []string{sourceNamespace}
		}
		payload.Backup = &protocol.BackupCommand{
			DataProtectionMode:      stringPayload(task.Payload, "dataProtectionMode"),
			ConsistencyGroup:        consistencyGroup,
			PlanID:                  task.ProtectionPlanID,
			Trigger:                 firstNonEmptyString(stringPayload(task.Payload, "trigger"), "manual"),
			SourceClusterID:         task.ClusterID,
			SourceNamespace:         sourceNamespace,
			SourceNamespaces:        sourceNamespaces,
			VeleroBackupName:        stringPayload(task.Payload, "veleroBackupName"),
			Scope:                   stringPayload(task.Payload, "scope"),
			IncludedResources:       stringSlicePayload(task.Payload, "includedResources"),
			ResourceSelection:       protocolResourceSelection(resourceSelectionPayload(task.Payload)),
			LabelSelector:           protocolLabelSelector(labelSelectorPayload(task.Payload)),
			StorageRepo:             stringPayload(task.Payload, "storageRepo"),
			IncludeClusterResources: boolPayload(task.Payload, "includeClusterResources"),
			ExcludedResources:       stringSlicePayload(task.Payload, "excludedResources"),
			Hooks:                   protocol.HookSet{},
		}
		if boolPayload(task.Payload, "snapshotStorageRequired") {
			configurations, err := r.snapshotStorageForBackup(task)
			if err != nil {
				return protocol.Message[protocol.TaskDispatchPayload]{}, err
			}
			payload.Backup.SnapshotStorage = &configurations
		}
	case "task-abort":
		if !r.hub.supportsTaskAbort(task.ClusterID) {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("upgrade the Comm-agent before force abort")
		}
		target, found, err := r.findTaskByID(task.ClusterID, stringPayload(task.Payload, "targetTaskId"))
		if err != nil || !found || !supportsTaskAbort(target.Type) {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("abort target task is unavailable")
		}
		targetDispatch, err := r.buildStoredTaskDispatch(target)
		if err != nil {
			return protocol.Message[protocol.TaskDispatchPayload]{}, err
		}
		payload.TaskAbort = &targetDispatch.Payload
		payload.Deadline = time.Now().UTC().Add(2 * time.Minute)
	case "backup-cancel":
		targetTaskID := stringPayload(task.Payload, "targetTaskId")
		if targetTaskID == "" {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("backup cancel target task id is required")
		}
		payload.Deadline = time.Now().UTC().Add(10 * time.Minute)
		payload.BackupCancel = &protocol.BackupCancelCommand{
			PlanID:           firstNonEmptyString(stringPayload(task.Payload, "planId"), task.ProtectionPlanID),
			TargetTaskID:     targetTaskID,
			VeleroBackupName: stringPayload(task.Payload, "veleroBackupName"),
			Reason:           firstNonEmptyString(stringPayload(task.Payload, "reason"), "user_requested"),
		}
	case "retention-cleanup":
		command := retentionCleanupCommandFromPayload(task.Payload)
		if len(command.RestorePoints) == 0 {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("retention cleanup has no restore points")
		}
		payload.Deadline = time.Now().UTC().Add(30 * time.Minute)
		payload.RetentionCleanup = command
	case "protection-cleanup":
		command := protectionCleanupCommandFromPayload(task.Payload)
		if (command.CleanupMode == "drill" || command.CleanupMode == "takeover") && !r.hub.supportsRecoveryOwnership(task.ClusterID) {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("upgrade the target Comm-agent before recovery cleanup")
		}
		if command.Force && !r.hub.supportsForceCleanup(task.ClusterID) {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("upgrade the source Comm-agent before force cleanup")
		}
		if command.PlanID == "" {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("protection cleanup plan id is required")
		}
		payload.Deadline = time.Now().UTC().Add(30 * time.Minute)
		payload.ProtectionCleanup = command
	case "agent-upgrade":
		payload.Deadline = time.Now().UTC().Add(10 * time.Minute)
		payload.AgentUpgrade = &protocol.AgentUpgradeCommand{
			ClusterID:         stringPayload(task.Payload, "clusterId"),
			Namespace:         stringPayload(task.Payload, "namespace"),
			Image:             stringPayload(task.Payload, "image"),
			Version:           stringPayload(task.Payload, "version"),
			ExpectedDigest:    stringPayload(task.Payload, "expectedDigest"),
			DeploymentName:    stringPayload(task.Payload, "deploymentName"),
			ContainerName:     stringPayload(task.Payload, "containerName"),
			RolloutAnnotation: stringPayload(task.Payload, "rolloutAnnotation"),
		}
		if payload.AgentUpgrade.ClusterID == "" {
			payload.AgentUpgrade.ClusterID = task.ClusterID
		}
		if payload.AgentUpgrade.Namespace == "" {
			payload.AgentUpgrade.Namespace = r.agentNamespaceForCluster(task.ClusterID)
		}
		if payload.AgentUpgrade.Image == "" {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("agent upgrade image is required")
		}
	case "cache-settings":
		payload.Deadline = time.Now().UTC().Add(10 * time.Minute)
		payload.CacheSettings = cacheSettingsCommandFromTask(task)
		transition, err := cacheTaskTransition(task)
		if err != nil {
			return protocol.Message[protocol.TaskDispatchPayload]{}, err
		}
		payload.CacheSettings.Transition = transition
	case "storage-validation":
		payload.Deadline = time.Now().UTC().Add(30 * time.Minute)
		payload.StorageValidation = &protocol.StorageValidationCommand{SourceOnly: boolPayload(task.Payload, "sourceOnly"), StorageClasses: stringSlicePayload(task.Payload, "storageClasses"), DiscoverOnly: boolPayload(task.Payload, "discoverOnly")}
		if selection, ok := task.Payload["selection"].(map[string]any); ok {
			conn, _ := r.hub.get(task.ClusterID)
			if !r.hub.supportsSnapshotStorageSelection(task.ClusterID, conn) {
				return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("Agent no longer supports explicit snapshot storage selection")
			}
			var parameters *map[string]string
			if raw, found := selection["temporaryParameters"]; found {
				encoded, err := json.Marshal(raw)
				if err != nil {
					return protocol.Message[protocol.TaskDispatchPayload]{}, err
				}
				values := map[string]string{}
				if err := json.Unmarshal(encoded, &values); err != nil {
					return protocol.Message[protocol.TaskDispatchPayload]{}, err
				}
				parameters = &values
			}
			payload.StorageValidation.Selection = &protocol.SnapshotStorageSelection{
				TemporaryParameters: parameters, TemplateStorageClass: stringPayload(selection, "templateStorageClass"), DeleteStorageClass: stringPayload(selection, "deleteStorageClass"), NewTemporaryClass: stringPayload(selection, "newTemporaryClass"), ExistingTemporaryClass: stringPayload(selection, "existingTemporaryClass"), Namespace: stringPayload(selection, "namespace"), PVC: stringPayload(selection, "pvc"), SnapshotClass: stringPayload(selection, "snapshotClass"),
			}
		}
	case "cache-cleanup":
		payload.Deadline = time.Now().UTC().Add(24 * time.Hour)
		payload.CacheSettings = &protocol.CacheSettingsCommand{Namespace: stringPayload(task.Payload, "namespace"), CleanupPaths: stringSlicePayload(task.Payload, "cleanupPaths")}
		transition, err := cacheTaskTransition(task)
		if err != nil {
			return protocol.Message[protocol.TaskDispatchPayload]{}, err
		}
		payload.CacheSettings.Transition = transition
		if len(payload.CacheSettings.CleanupPaths) == 0 {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("cache cleanup paths are required")
		}
	case "velero-upgrade":
		payload.Deadline = time.Now().UTC().Add(15 * time.Minute)
		payload.VeleroUpgrade = &protocol.VeleroUpgradeCommand{
			OADP: boolPayload(task.Payload, "oadp"), CatalogImage: stringPayload(task.Payload, "catalogImage"),
			OADPPackage: stringPayload(task.Payload, "oadpPackage"), OADPChannel: stringPayload(task.Payload, "oadpChannel"),
			OADPTargetCSV: stringPayload(task.Payload, "oadpTargetCsv"),
			ClusterID:     task.ClusterID, Namespace: firstNonEmptyString(stringPayload(task.Payload, "namespace"), r.dataProtectionNamespaceForCluster(task.ClusterID)),
			Image: stringPayload(task.Payload, "image"), Version: stringPayload(task.Payload, "version"), ExpectedDigest: stringPayload(task.Payload, "expectedDigest"),
			DeploymentName: stringPayload(task.Payload, "deploymentName"), DaemonSetName: stringPayload(task.Payload, "daemonSetName"),
			AWSPluginImage: stringPayload(task.Payload, "awsPluginImage"), AzurePluginImage: stringPayload(task.Payload, "azurePluginImage"), GCPPluginImage: stringPayload(task.Payload, "gcpPluginImage"),
			ConcurrentBackups: int(int64FromAny(task.Payload["concurrentBackups"])), NodeAgentConcurrency: int(int64FromAny(task.Payload["nodeAgentConcurrency"])),
			PrepareQueueLength: int(int64FromAny(task.Payload["prepareQueueLength"])), CacheStorageClass: stringPayload(task.Payload, "cacheStorageClass"),
			CacheResidentThresholdMB: int(int64FromAny(task.Payload["cacheResidentThresholdMB"])),
			CacheLimitMB:             int(int64FromAny(task.Payload["cacheLimitMB"])),
			CRDsURL:                  stringPayload(task.Payload, "crdsUrl"),
		}
		if payload.VeleroUpgrade.Image == "" {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("velero upgrade image is required")
		}
	case "restore", "drill", "takeover":
		if task.Type == "drill" {
			payload.Deadline = time.Time{}
		}
		sourceNamespace := stringPayload(task.Payload, "sourceNamespace")
		sourceNamespaces := stringSlicePayload(task.Payload, "sourceNamespaces")
		if len(sourceNamespaces) == 0 && sourceNamespace != "" {
			sourceNamespaces = []string{sourceNamespace}
		}
		payload.Restore = &protocol.RestoreCommand{
			RestorePointID:             stringPayload(task.Payload, "restorePointId"),
			VeleroBackupName:           stringPayload(task.Payload, "veleroBackupName"),
			StorageRepo:                stringPayload(task.Payload, "storageRepo"),
			SourceNamespace:            sourceNamespace,
			SourceNamespaces:           sourceNamespaces,
			TargetNamespace:            stringPayload(task.Payload, "targetNamespace"),
			TargetNamespaces:           stringMapPayload(task.Payload, "targetNamespaces"),
			TargetMode:                 stringPayload(task.Payload, "targetMode"),
			RestoreMode:                stringPayload(task.Payload, "restoreMode"),
			ArtifactMode:               stringPayload(task.Payload, "artifactMode"),
			ConflictPolicy:             stringPayload(task.Payload, "conflictPolicy"),
			IncludeClusterScoped:       boolPayload(task.Payload, "includeClusterScoped"),
			UseTransforms:              boolPayload(task.Payload, "useTransforms"),
			TransformPreset:            stringPayload(task.Payload, "transformPreset"),
			StorageProfileMode:         stringPayload(task.Payload, "storageProfileMode"),
			AlternateProfileID:         stringPayload(task.Payload, "alternateProfileId"),
			IncludedResources:          stringSlicePayload(task.Payload, "includedResources"),
			ExcludedResources:          stringSlicePayload(task.Payload, "excludedResources"),
			StorageClassMappings:       stringMapPayload(task.Payload, "storageClassMappings"),
			ImageMappings:              stringMapPayload(task.Payload, "imageMappings"),
			ServiceNodePortMappings:    intMapPayload(task.Payload, "serviceNodePortMappings"),
			WaitForWorkloads:           boolPayload(task.Payload, "waitForWorkloads"),
			RunValidation:              boolPayload(task.Payload, "runValidation"),
			ForceStart:                 boolPayload(task.Payload, "forceStart"),
			ContentCatalogLoaded:       boolPayload(task.Payload, "contentCatalogLoaded"),
			PersistentDataExpected:     boolPayload(task.Payload, "persistentDataExpected"),
			ReadinessExpectationsKnown: boolPayload(task.Payload, "readinessExpectationsKnown"),
			RuntimeWorkloadsExpected:   boolPayload(task.Payload, "runtimeWorkloadsExpected"),
			ExpectedPVCs:               stringSlicePayload(task.Payload, "expectedPvcs"),
		}
		if task.RestorePointID != "" {
			if point, ok, err := r.store.GetRestorePoint(task.RestorePointID); err == nil && ok {
				if err := r.attachConsistencyRestoreEvidence(task, point, payload.Restore); err != nil {
					return protocol.Message[protocol.TaskDispatchPayload]{}, err
				}
				if index, ready := restorePointContentIndex(point); ready && index.Status == "ready" && !index.Truncated {
					payload.Restore.ReadinessExpectationsKnown = true
					payload.Restore.RuntimeWorkloadsExpected, payload.Restore.ExpectedPVCs = readinessExpectationsFromCatalog(index.Resources, sourceNamespaces)
					payload.Restore.NamespaceReadiness = namespaceReadinessFromCatalog(index.Resources, sourceNamespaces)
					payload.Restore.ContentCatalogLoaded = true
				}
			} else {
				return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("restore point is unavailable for verified dispatch")
			}
		}
	case "unregister":
		payload.Deadline = time.Now().UTC().Add(10 * time.Minute)
		payload.Unregister = &protocol.UnregisterCommand{
			ClusterID:       stringPayload(task.Payload, "clusterId"),
			Namespace:       stringPayload(task.Payload, "namespace"),
			DeleteVelero:    boolPayload(task.Payload, "deleteVelero"),
			DeleteNamespace: boolPayload(task.Payload, "deleteNamespace"),
			Reason:          stringPayload(task.Payload, "reason"),
		}
		if payload.Unregister.ClusterID == "" {
			payload.Unregister.ClusterID = task.ClusterID
		}
		if payload.Unregister.Namespace == "" {
			payload.Unregister.Namespace = r.agentNamespaceForCluster(task.ClusterID)
		}
	case "control-plane-handover":
		rollbackDeadline, err := time.Parse(time.RFC3339Nano, stringPayload(task.Payload, "rollbackDeadline"))
		if err != nil {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("control-plane handover rollback deadline is invalid")
		}
		payload.Deadline = rollbackDeadline
		payload.ControlPlaneHandover = &protocol.ControlPlaneHandoverCommand{
			Action:             stringPayload(task.Payload, "action"),
			MigrationID:        stringPayload(task.Payload, "migrationId"),
			TargetEndpoint:     stringPayload(task.Payload, "targetEndpoint"),
			TargetInstallToken: stringPayload(task.Payload, "targetInstallToken"),
			RollbackDeadline:   rollbackDeadline,
		}
		if payload.ControlPlaneHandover.Action == "" || payload.ControlPlaneHandover.MigrationID == "" {
			return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("control-plane handover action and migration ID are required")
		}
	default:
		return protocol.Message[protocol.TaskDispatchPayload]{}, errors.New("unsupported task type for redispatch")
	}
	return protocol.Message[protocol.TaskDispatchPayload]{
		Version:     protocol.Version,
		MessageID:   store.NewPublicID(),
		MessageKind: protocol.MessageKindRequest,
		Type:        protocol.MessagePlatformTaskDispatch,
		ClusterID:   task.ClusterID,
		Timestamp:   time.Now().UTC(),
		Payload:     payload,
	}, nil
}

func cacheSettingsCommandFromTask(task store.Task) *protocol.CacheSettingsCommand {
	return &protocol.CacheSettingsCommand{Namespace: stringPayload(task.Payload, "namespace"), RootPath: stringPayload(task.Payload, "rootPath"), IndexPath: stringPayload(task.Payload, "indexPath"), DrillPath: stringPayload(task.Payload, "drillPath"), IndexEnabled: boolPayload(task.Payload, "indexEnabled"), IndexMaxGiB: int(int64FromAny(task.Payload["indexMaxGiB"])), DrillEnabled: boolPayload(task.Payload, "drillEnabled"), DrillMaxGiB: int(int64FromAny(task.Payload["drillMaxGiB"])), Clean: boolPayload(task.Payload, "clean")}
}

func cacheTaskTransition(task store.Task) (*protocol.CacheSettingsTransition, error) {
	if task.Payload["transition"] == nil {
		return nil, nil
	}
	raw, err := json.Marshal(task.Payload["transition"])
	if err != nil {
		return nil, err
	}
	var transition *protocol.CacheSettingsTransition
	if err := json.Unmarshal(raw, &transition); err != nil {
		return nil, err
	}
	if transition == nil {
		return nil, nil
	}
	if transition.IsolationID == "" || len(transition.Nodes) == 0 || len(transition.Paths) == 0 {
		return nil, errors.New("invalid cache transition snapshot")
	}
	return transition, nil
}
