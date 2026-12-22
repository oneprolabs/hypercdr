package httpserver

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gorilla/websocket"
	"hypercdr-platform/platform/backend/internal/protocol"
	"hypercdr-platform/platform/backend/internal/store"
	"strings"
	"time"
)

func (r *Router) readAgentMessages(conn *websocket.Conn, clusterID string) {
	for {
		var meta struct {
			Type      string `json:"type"`
			ClusterID string `json:"clusterId"`
			Version   string `json:"version"`
		}
		_, data, err := conn.ReadMessage()
		if err != nil {
			r.logger.Info("agent websocket closed", "cluster_id", clusterID, "error", err)
			return
		}
		if err := json.Unmarshal(data, &meta); err != nil {
			r.logger.Warn("failed to decode agent message metadata", "cluster_id", clusterID, "error", err)
			return
		}
		if err := protocol.ValidateV1Message(data, protocol.AgentToPlatform, clusterID); err != nil {
			r.logger.Warn("rejected agent message envelope", "cluster_id", clusterID, "type", meta.Type)
			continue
		}

		switch meta.Type {
		case protocol.MessageAgentHeartbeat:
			var heartbeat protocol.Message[protocol.HeartbeatPayload]
			if err := json.Unmarshal(data, &heartbeat); err != nil {
				r.logger.Warn("failed to decode heartbeat", "cluster_id", clusterID, "error", err)
				return
			}
			updated, ok, err := r.store.UpdateHeartbeat(store.HeartbeatInput{
				NodeCacheUsageSupported:    heartbeat.Payload.NodeCacheUsageSupported,
				CacheObservationPending:    heartbeat.Payload.CacheObservationPending,
				CacheState:                 heartbeat.Payload.CacheState,
				ClusterID:                  clusterID,
				Status:                     heartbeat.Payload.Status,
				AgentVersion:               heartbeat.Payload.AgentVersion,
				AgentImage:                 heartbeat.Payload.AgentImage,
				AgentImageID:               heartbeat.Payload.AgentImageID,
				AgentImageDigest:           heartbeat.Payload.AgentImageDigest,
				VeleroStatus:               heartbeat.Payload.VeleroStatus,
				VeleroVersion:              heartbeat.Payload.VeleroVersion,
				VeleroImage:                heartbeat.Payload.VeleroImage,
				VeleroImageDigest:          heartbeat.Payload.VeleroImageDigest,
				VeleroServerReady:          heartbeat.Payload.VeleroServerReady,
				VeleroNodeAgentDesired:     heartbeat.Payload.VeleroNodeAgentDesired,
				VeleroNodeAgentReady:       heartbeat.Payload.VeleroNodeAgentReady,
				VeleroNodeAgentImageDigest: heartbeat.Payload.VeleroNodeAgentImageDigest,
				ActiveTasks:                heartbeat.Payload.ActiveTasks,
			})
			if err != nil {
				r.logger.Error("failed to update heartbeat", "cluster_id", clusterID, "error", err)
				return
			}
			if !ok {
				r.logger.Warn("heartbeat for unknown cluster", "cluster_id", clusterID)
				return
			}
			r.completeAgentUpgradeAfterHeartbeat(updated)
			r.completeVeleroUpgradeAfterHeartbeat(updated)
			r.logger.Info("agent heartbeat",
				"cluster_id", updated.ID,
				"status", updated.Status,
				"last_inventory_at", heartbeat.Payload.LastInventoryAt,
			)
		case protocol.MessageAgentInventoryReport:
			var inventory protocol.Message[protocol.InventoryReportPayload]
			if err := json.Unmarshal(data, &inventory); err != nil {
				r.logger.Warn("failed to decode inventory report", "cluster_id", clusterID, "error", err)
				return
			}
			if inventory.Payload.Scope == protocol.SnapshotStorageInventoryScope {
				status, found := r.getInventoryRequestStatus(clusterID, inventory.Payload.RequestID)
				if found && status.Scope == inventory.Payload.Scope && status.MessageID == inventory.Payload.AckMessageID {
					r.completeInventoryRequest(clusterID, inventory.Payload)
				}
				continue
			}
			if inventory.Payload.Scope == "cache-usage" {
				writer, supported := r.store.(interface {
					SaveClusterCacheUsage(string, map[string]any) error
				})
				var saveError error
				if !supported {
					saveError = errors.New("cache usage persistence unavailable")
				} else {
					saveError = writer.SaveClusterCacheUsage(clusterID, inventory.Payload.CacheUsage)
				}
				if saveError != nil {
					r.logger.Error("failed to save cache usage", "cluster_id", clusterID, "error", saveError)
					r.failInventoryRequest(clusterID, protocol.MessageErrorPayload{RequestID: inventory.Payload.RequestID, ErrorCode: "CACHE_USAGE_SAVE_FAILED", Message: "Unable to save node cache usage. Please retry."})
				} else if inventory.Payload.CacheUsage["phase"] == "failed" {
					r.failInventoryRequest(clusterID, protocol.MessageErrorPayload{RequestID: inventory.Payload.RequestID, ErrorCode: "CACHE_USAGE_COLLECTION_FAILED", Message: "Unable to collect node cache usage. Previous measurements are retained."})
				} else {
					r.completeInventoryRequest(clusterID, inventory.Payload)
				}
				continue
			}
			apps := make([]store.Application, 0, len(inventory.Payload.Apps))
			for _, app := range inventory.Payload.Apps {
				workloadCount := app.Resources.Deployments + app.Resources.StatefulSets + app.Resources.DaemonSets + app.Resources.Jobs + app.Resources.CronJobs
				resourceSummary := map[string]any{
					"deployments":     app.Resources.Deployments,
					"statefulsets":    app.Resources.StatefulSets,
					"daemonsets":      app.Resources.DaemonSets,
					"jobs":            app.Resources.Jobs,
					"cronjobs":        app.Resources.CronJobs,
					"services":        app.Resources.Services,
					"ingresses":       app.Resources.Ingresses,
					"networkPolicies": app.Resources.NetworkPolicies,
					"configmaps":      app.Resources.ConfigMaps,
					"secrets":         app.Resources.Secrets,
					"serviceAccounts": app.Resources.ServiceAccounts,
					"pvcs":            app.Resources.PVCs,
					"pvCapacityBytes": app.Resources.PVCapacityBytes,
					"ageSeconds":      app.AgeSeconds,
				}
				if len(app.Resources.Categories) > 0 {
					resourceSummary["categories"] = app.Resources.Categories
				}
				if app.Resources.DRSupport != nil {
					resourceSummary["drSupport"] = app.Resources.DRSupport
				}
				apps = append(apps, store.Application{
					Namespace:       app.Namespace,
					Name:            app.Namespace,
					Status:          app.Status,
					Labels:          app.Labels,
					WorkloadCount:   workloadCount,
					ServiceCount:    app.Resources.Services,
					IngressCount:    app.Resources.Ingresses,
					ConfigMapCount:  app.Resources.ConfigMaps,
					SecretCount:     app.Resources.Secrets,
					PVCCount:        app.Resources.PVCs,
					PVCapacityBytes: app.Resources.PVCapacityBytes,
					ResourceSummary: resourceSummary,
					LastCollectedAt: inventory.Payload.CollectedAt,
				})
			}
			// Summary reports contain the complete node list even when Full is
			// false (periodic collection). Normalize both legacy and current scope.
			// Capability-only reports must retain their summary.
			allInOne := false
			if len(inventory.Payload.Nodes) == 1 {
				for _, app := range apps {
					switch app.Namespace {
					case "kube-system", "kube-public", "kube-node-lease", "hypercdr-agent":
						continue
					}
					if app.WorkloadCount > 0 {
						allInOne = true
						break
					}
				}
			}
			if inventory.Payload.Scope == "" || inventory.Payload.Scope == "summary" {
				inventory.Payload.Cluster.NodeCount = 0
				for _, node := range inventory.Payload.Nodes {
					if allInOne || protocol.IsWorkerNodeRole(node.Role) {
						inventory.Payload.Cluster.NodeCount++
					}
				}
			}
			updated, ok, err := r.store.ApplyInventory(store.InventoryInput{
				ClusterID:            clusterID,
				KubeVersion:          inventory.Payload.Cluster.KubeVersion,
				VeleroStatus:         inventory.Payload.Velero.Status,
				NodeCount:            inventory.Payload.Cluster.NodeCount,
				NamespaceCount:       inventory.Payload.Cluster.NamespaceCount,
				Nodes:                mapInventoryNodes(inventory.Payload.Nodes),
				StorageClasses:       mapInventoryStorageClasses(inventory.Payload.StorageClasses),
				APIResources:         mapInventoryAPIResources(inventory.Payload.APIResources),
				NamespaceAPIs:        mapInventoryNamespaceAPIs(inventory.Payload.NamespaceAPIs),
				Capabilities:         mapInventoryCapabilities(inventory.Payload.Capabilities),
				CapabilityScan:       inventory.Payload.Scope == "capabilities",
				CapabilityNamespace:  inventory.Payload.Namespace,
				CapabilitiesComplete: inventory.Payload.CapabilitiesComplete,
				Apps:                 apps,
				CollectedAt:          inventory.Payload.CollectedAt,
				Hash:                 inventory.Payload.InventoryHash,
			})
			if err != nil {
				r.logger.Error("failed to apply inventory", "cluster_id", clusterID, "error", err)
				r.failInventoryRequest(clusterID, protocol.MessageErrorPayload{
					RequestID: inventory.Payload.RequestID,
					ErrorCode: "INVENTORY_APPLY_FAILED",
					Message:   "Unable to save cluster inventory. Please retry.",
				})
				continue
			}
			if !ok {
				r.logger.Warn("inventory for unknown cluster", "cluster_id", clusterID)
				return
			}
			if r.editionMetering != nil && (inventory.Payload.Scope == "" || inventory.Payload.Scope == "summary") {
				nodes := make([]EditionMeteredNode, 0, len(inventory.Payload.Nodes))
				for _, node := range inventory.Payload.Nodes {
					billable := allInOne || protocol.IsWorkerNodeRole(node.Role)
					nodes = append(nodes, EditionMeteredNode{Name: node.Name, Billable: billable})
				}
				if meterErr := r.editionMetering(r.backgroundContext(), EditionMeteringEvent{Operation: "cluster.inventory", TenantID: updated.TenantID, ClusterID: updated.ID, Nodes: nodes}); meterErr != nil {
					r.logger.Error("failed to record edition metering inventory", "cluster_id", updated.ID, "error", meterErr)
				}
			}
			r.logger.Info("agent inventory applied",
				"cluster_id", updated.ID,
				"node_count", updated.NodeCount,
				"application_count", updated.ApplicationCount,
			)
			r.ingestVeleroBackupsFromInventory(clusterID, inventory.Payload.Velero.RecentBackups)
			r.completeInventoryRequest(clusterID, inventory.Payload)
		case protocol.MessageAgentMessageError:
			var messageError protocol.Message[protocol.MessageErrorPayload]
			if err := json.Unmarshal(data, &messageError); err != nil {
				r.logger.Warn("failed to decode agent message error", "cluster_id", clusterID, "error", err)
				return
			}
			r.logger.Warn("agent rejected platform message",
				"cluster_id", clusterID,
				"ack_message_id", messageError.Payload.AckMessageID,
				"ack_type", messageError.Payload.AckType,
				"request_id", messageError.Payload.RequestID,
				"task_id", messageError.Payload.TaskID,
				"error_code", messageError.Payload.ErrorCode,
				"message", messageError.Payload.Message,
				"retryable", messageError.Payload.Retryable,
			)
			if messageError.Payload.AckType == protocol.MessagePlatformInventoryRequest {
				r.failInventoryRequest(clusterID, messageError.Payload)
			}
		case protocol.MessageAgentLogReport:
			var report protocol.Message[protocol.LogReportPayload]
			if err := json.Unmarshal(data, &report); err != nil {
				r.logger.Warn("failed to decode agent log report", "cluster_id", clusterID, "error", err)
				continue
			}
			clusters, _ := r.store.ListClusters()
			tenantID := ""
			for _, cluster := range clusters {
				if cluster.ID == clusterID {
					tenantID = cluster.TenantID
					break
				}
			}
			if tenantID == "" {
				r.logger.Warn("log report for unknown cluster", "cluster_id", clusterID)
				report.Payload.ErrorCode = "CLUSTER_NOT_FOUND"
				report.Payload.Message = "The cluster associated with the log report no longer exists."
			} else if report.Payload.ErrorCode != "" {
				_, _ = r.store.CreateDiagnosticLog(store.DiagnosticLogInput{TenantID: tenantID, Scope: "tenant", Level: "error", Component: report.Payload.Component, Operation: "collect_logs", Message: report.Payload.Message, ClusterID: clusterID, RequestID: report.Payload.RequestID, ErrorCode: report.Payload.ErrorCode})
			} else {
				for _, entry := range report.Payload.Entries {
					message := sanitizeDiagnosticMessage(entry.Message)
					fingerprint := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{clusterID, entry.Component, entry.Pod, entry.Node, entry.Timestamp.UTC().Format(time.RFC3339Nano), message}, "\x00"))))
					_, err := r.store.CreateDiagnosticLog(store.DiagnosticLogInput{TenantID: tenantID, Scope: "tenant", Level: entry.Level, Component: entry.Component, Operation: "container_log", Message: message, ClusterID: clusterID, RequestID: report.Payload.RequestID, EventAt: entry.Timestamp, Fingerprint: fingerprint, Details: map[string]any{"pod": entry.Pod, "node": entry.Node, "sourceTimestamp": entry.Timestamp}})
					if err != nil {
						r.logger.Error("persist agent log entry failed", "cluster_id", clusterID, "request_id", report.Payload.RequestID, "error", err)
						report.Payload.ErrorCode = "LOG_PERSIST_FAILED"
						report.Payload.Message = "The logs were collected but could not be saved by the platform."
						break
					}
				}
			}
			// Notify the waiting HTTP request only after every entry has been persisted.
			// A completed response therefore guarantees that an immediate query can see the logs.
			r.logRequestMu.Lock()
			waiter := r.logRequests[agentRequestKey(clusterID, report.Payload.RequestID)]
			r.logRequestMu.Unlock()
			if waiter != nil {
				select {
				case waiter <- report.Payload:
				default:
				}
			}
		case protocol.MessageAgentBackupContentReport:
			var report protocol.Message[protocol.BackupContentReportPayload]
			if err := json.Unmarshal(data, &report); err != nil {
				r.logger.Warn("failed to decode backup contents report", "cluster_id", clusterID, "error", err)
				continue
			}
			r.backupContentRequestMu.Lock()
			waiter := r.backupContentRequests[agentRequestKey(clusterID, report.Payload.RequestID)]
			r.backupContentRequestMu.Unlock()
			if waiter != nil {
				select {
				case waiter <- report.Payload:
				default:
				}
			}
		case protocol.MessageAgentTaskAccepted:
			var accepted protocol.Message[protocol.TaskAcceptedPayload]
			if err := json.Unmarshal(data, &accepted); err != nil {
				r.logger.Warn("failed to decode task accepted", "cluster_id", clusterID, "error", err)
				return
			}
			if strings.TrimSpace(accepted.Payload.TaskID) == "" {
				r.logger.Warn("ignored task accepted without task id", "cluster_id", clusterID, "command_id", accepted.Payload.CommandID)
				continue
			}
			existing, found, lookupErr := r.findTaskByID(clusterID, accepted.Payload.TaskID)
			if lookupErr != nil || !found || (accepted.Payload.CommandID != "" && existing.CommandID != "" && accepted.Payload.CommandID != existing.CommandID) {
				r.logger.Warn("ignored task accepted with invalid task identity", "cluster_id", clusterID, "task_id", accepted.Payload.TaskID, "command_id", accepted.Payload.CommandID)
				continue
			}
			if !existing.CompletedAt.IsZero() || existing.Payload["backupResult"] != nil || boolPayload(existing.Payload, "abortRequested") {
				continue
			}
			_, _, err := r.store.UpdateTaskStatus(store.TaskStatusInput{
				TaskID:       accepted.Payload.TaskID,
				Status:       "accepted",
				Progress:     0,
				MarkAccepted: true,
			})
			if err != nil {
				r.logger.Error("failed to update accepted task", "task_id", accepted.Payload.TaskID, "error", err)
				return
			}
			_ = r.store.AddTaskEvent(store.TaskEventInput{TaskID: accepted.Payload.TaskID, Level: "info", Reason: "accepted", Message: "agent accepted task"})
		case protocol.MessageAgentTaskProgress:
			var progress protocol.Message[protocol.TaskProgressPayload]
			if err := json.Unmarshal(data, &progress); err != nil {
				r.logger.Warn("failed to decode task progress", "cluster_id", clusterID, "error", err)
				return
			}
			existing, ok, err := r.findTaskByID(clusterID, progress.Payload.TaskID)
			if err != nil || !ok {
				r.logger.Warn("ignored progress for unknown task", "cluster_id", clusterID, "task_id", progress.Payload.TaskID, "error", err)
				continue
			}
			if !existing.CompletedAt.IsZero() || !isActiveTaskStatus(existing.Status) || boolPayload(existing.Payload, "abortRequested") {
				r.logger.Info("ignored late progress for terminal task", "task_id", existing.ID, "status", existing.Status)
				continue
			}
			if progress.Payload.CommandID != "" && existing.CommandID != "" && progress.Payload.CommandID != existing.CommandID {
				r.logger.Warn("ignored progress with mismatched command", "task_id", existing.ID, "command_id", progress.Payload.CommandID)
				continue
			}
			if !isActiveTaskStatus(progress.Payload.Status) {
				r.logger.Warn("ignored terminal status in task progress", "task_id", existing.ID, "status", progress.Payload.Status)
				continue
			}
			if existing.Type == "backup" && (existing.Status == "finalizing" || existing.Payload["backupResult"] != nil) {
				continue
			}
			if incoming := progress.Payload.SizeProgressV2; incoming != nil {
				current := mapFromAny(existing.Payload["sizeProgressV2"])
				if staleSizeProgress(current, incoming) {
					continue
				}
			}
			_, _, err = r.store.UpdateTaskStatus(store.TaskStatusInput{
				TaskID:      progress.Payload.TaskID,
				Status:      progress.Payload.Status,
				Progress:    progress.Payload.Progress,
				Payload:     taskProgressPayloadPatch(progress.Payload),
				MarkStarted: true,
			})
			if err != nil {
				r.logger.Error("failed to update task progress", "task_id", progress.Payload.TaskID, "error", err)
				return
			}
			reason := "progress"
			if progress.Payload.Velero["readinessChanged"] == true {
				reason = "workload_readiness_changed"
			}
			if progress.Payload.Velero["readinessChanged"] != false {
				level := readinessEventLevel(progress.Payload.Velero)
				input := store.TaskEventInput{
					TaskID:  progress.Payload.TaskID,
					Level:   level,
					Reason:  reason,
					Message: progress.Payload.Message,
					Payload: map[string]any{"velero": progress.Payload.Velero},
				}
				if reason == "workload_readiness_changed" {
					_ = r.store.AddTaskEvent(input)
				} else {
					_ = r.addTaskEventIfChanged(input)
				}
			}
		case protocol.MessageAgentVeleroEvent:
			var event protocol.Message[protocol.VeleroEventPayload]
			if err := json.Unmarshal(data, &event); err != nil {
				r.logger.Warn("failed to decode velero event", "cluster_id", clusterID, "error", err)
				return
			}
			task, err := r.handleVeleroBackupEvent(clusterID, event.Payload)
			if err != nil {
				if event.Payload.AckRequired {
					_ = r.writeEventError(conn, clusterID, event.AgentID, event.MessageID, event.Type, event.Payload.TaskID, event.Payload.CommandID, "VELERO_EVENT_HANDLE_FAILED", err.Error(), true)
				}
				continue
			}
			if event.Payload.AckRequired {
				taskID := event.Payload.TaskID
				commandID := event.Payload.CommandID
				if taskID == "" && task.ID != "" {
					taskID = task.ID
				}
				if commandID == "" && task.CommandID != "" {
					commandID = task.CommandID
				}
				_ = r.writeEventAck(conn, clusterID, event.AgentID, event.MessageID, event.Type, taskID, commandID)
			}
		case protocol.MessageAgentTaskCompleted:
			var completed protocol.Message[protocol.TaskCompletedPayload]
			if err := json.Unmarshal(data, &completed); err != nil {
				r.logger.Warn("failed to decode task completed", "cluster_id", clusterID, "error", err)
				return
			}
			if strings.TrimSpace(completed.Payload.TaskID) == "" {
				r.logger.Warn("ignored task completion without task id", "cluster_id", clusterID, "command_id", completed.Payload.CommandID)
				continue
			}
			existingTask, ok, err := r.findTaskByID(clusterID, completed.Payload.TaskID)
			if err != nil {
				r.logger.Error("failed to load task before completion", "task_id", completed.Payload.TaskID, "error", err)
				if completed.Payload.AckRequired {
					_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID, "TASK_COMPLETE_FAILED", err.Error(), true)
				}
				return
			}
			if !ok {
				r.logger.Error("task not found before completion", "task_id", completed.Payload.TaskID)
				if completed.Payload.AckRequired {
					_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID, "TASK_NOT_FOUND", "task not found", true)
				}
				return
			}
			if boolPayload(existingTask.Payload, "abortRequested") || ((existingTask.Type == "cache-settings" || existingTask.Type == "cache-cleanup") && isTerminalTaskStatus(existingTask.Status)) {
				if completed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, existingTask.ID, completed.Payload.CommandID)
				}
				continue
			}
			if existingTask.Type == "task-abort" {
				if completed.Payload.CommandID != existingTask.CommandID {
					_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, existingTask.ID, completed.Payload.CommandID, "TASK_IDENTITY_MISMATCH", "Abort result does not match its command.", false)
					continue
				}
				if err := r.finishTaskAbort(clusterID, existingTask, completed.Payload); err != nil {
					_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, existingTask.ID, completed.Payload.CommandID, "TASK_ABORT_SAVE_FAILED", err.Error(), true)
				} else if completed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, existingTask.ID, completed.Payload.CommandID)
				}
				continue
			}
			if existingTask.Type == "plan-capacity" {
				if existingTask.CommandID != completed.Payload.CommandID {
					_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID, "CAPACITY_COMMAND_MISMATCH", "Capacity command does not match", false)
					continue
				}
				if existingTask.Status != "failed" && existingTask.Status != "cancelled" {
					err = r.persistCapacityReport(existingTask, completed.Payload.PlanCapacity)
					if err == nil {
						_, _, err = r.store.UpdateTaskStatus(store.TaskStatusInput{TaskID: existingTask.ID, Status: "succeeded", Progress: 100, MarkDone: true, Payload: map[string]any{"capacityReport": completed.Payload.PlanCapacity}})
					}
					if err != nil {
						_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID, "CAPACITY_RESULT_SAVE_FAILED", err.Error(), true)
						continue
					}
					_ = r.addTaskEventIfChanged(store.TaskEventInput{TaskID: existingTask.ID, Level: "info", Reason: "completed", Message: "Plan capacity collection completed", Payload: map[string]any{"capacityReport": completed.Payload.PlanCapacity}})
				}
				if completed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID)
				}
				continue
			}
			if existingTask.Type == "backup" && isForceStoppedBackupTask(existingTask) {
				_ = r.store.AddTaskEvent(store.TaskEventInput{
					TaskID:  existingTask.ID,
					Level:   "warning",
					Reason:  "completion_after_cancel",
					Message: "Ignored backup completion because force stop already finalized this sync task.",
					Payload: map[string]any{"velero": completed.Payload.Velero},
				})
				if completed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID)
				}
				continue
			}
			if existingTask.Type == "backup-cancel" {
				if err := r.finishBackupCancelTask(clusterID, existingTask, completed.Payload); err != nil {
					r.logger.Error("failed to finish backup cancel task", "task_id", completed.Payload.TaskID, "error", err)
					if completed.Payload.AckRequired {
						_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID, "BACKUP_CANCEL_FINISH_FAILED", err.Error(), true)
					}
					return
				}
				if completed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID)
				}
				continue
			}
			if existingTask.Type == "agent-upgrade" || existingTask.Type == "velero-upgrade" {
				completionPatch := taskCompletedPayloadPatch(completed.Payload)
				if boolPayload(existingTask.Payload, "syncSettingsApply") {
					completionPatch["syncRuntimeRolloutCompleted"] = true
				}
				progress := 70
				reason := "waiting_for_reconnect"
				message := "agent deployment updated; waiting for the new agent to reconnect"
				if existingTask.Type == "velero-upgrade" {
					progress = 90
					reason = "waiting_for_verification"
					message = "velero rollout completed; waiting for server and node-agent digest verification"
				}
				_, _, err = r.store.UpdateTaskStatus(store.TaskStatusInput{
					TaskID:      existingTask.ID,
					Status:      "running",
					Progress:    progress,
					Payload:     completionPatch,
					MarkStarted: true,
				})
				if err != nil {
					r.logger.Error("failed to mark agent upgrade waiting for reconnect", "task_id", existingTask.ID, "error", err)
					return
				}
				_ = r.addTaskEventIfChanged(store.TaskEventInput{
					TaskID: existingTask.ID, Level: "info", Reason: reason, Message: message,
				})
				if completed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID)
				}
				continue
			}
			patch := taskCompletedPayloadPatch(completed.Payload)
			if existingTask.Type == "backup" {
				if err := r.acceptBackupCompletion(existingTask, completed.Payload); err != nil {
					r.logger.Error("backup execution result rejected", "task_id", existingTask.ID, "error", err)
					if completed.Payload.AckRequired {
						retryable := !errors.Is(err, store.ErrBackupResultConflict)
						_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, existingTask.ID, completed.Payload.CommandID, "BACKUP_RESULT_REJECTED", err.Error(), retryable)
					}
					continue
				}
				if completed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, existingTask.ID, completed.Payload.CommandID)
				}
				continue
			}
			cleanupMode := stringPayload(existingTask.Payload, "cleanupMode")
			if existingTask.Type == "protection-cleanup" && cleanupMode != "drill" && cleanupMode != "takeover" {
				patch["cleanupAgentCompleted"] = true
				task, _, err := r.store.UpdateTaskStatus(store.TaskStatusInput{
					TaskID: existingTask.ID, Status: "finalizing", Progress: 95, Payload: patch,
				})
				if err != nil {
					r.logger.Error("failed to record agent cleanup completion", "task_id", existingTask.ID, "error", err)
					if completed.Payload.AckRequired {
						_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, existingTask.ID, completed.Payload.CommandID, "TASK_FINALIZE_FAILED", err.Error(), true)
					}
					continue
				}
				_ = r.addTaskEventIfChanged(store.TaskEventInput{
					TaskID: task.ID, Level: "info", Reason: "cleanup_agent_completed",
					Message: completed.Payload.Message, Payload: map[string]any{"velero": completed.Payload.Velero},
				})
				if completed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, task.ID, completed.Payload.CommandID)
				}
				r.startWorker(func() { r.finishProtectionCleanupTask(task) })
				continue
			}
			var pendingCacheCleanup *store.Task
			if existingTask.Type == "cache-settings" {
				cleanupPaths := stringSlicePayload(existingTask.Payload, "cleanupPaths")
				if len(cleanupPaths) > 0 {
					cleanupTask, createErr := r.store.CreateTask(store.TaskInput{ClusterID: clusterID, Type: "cache-cleanup", Status: "queued", CommandID: store.NewPublicID(), Payload: map[string]any{"cacheSettingsTaskId": existingTask.ID, "cleanupPaths": cleanupPaths, "transition": existingTask.Payload["transition"], "namespace": stringPayload(existingTask.Payload, "namespace"), "requestedBy": existingTask.Payload["requestedBy"]}})
					if createErr != nil {
						r.logger.Error("failed to persist cache cleanup continuation", "task_id", existingTask.ID, "error", createErr)
						if completed.Payload.AckRequired {
							_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, existingTask.ID, completed.Payload.CommandID, "CACHE_CLEANUP_CREATE_FAILED", createErr.Error(), true)
						}
						continue
					}
					pendingCacheCleanup = &cleanupTask
				}
			}
			existingTask, _, err = r.store.UpdateTaskStatus(store.TaskStatusInput{
				TaskID:      completed.Payload.TaskID,
				Status:      "finalizing",
				Progress:    100,
				Payload:     patch,
				MarkStarted: true,
			})
			if err != nil {
				r.logger.Error("failed to mark task finalizing", "task_id", completed.Payload.TaskID, "error", err)
				if completed.Payload.AckRequired {
					_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID, "TASK_FINALIZE_FAILED", err.Error(), true)
				}
				return
			}
			finalizingMessage := "finalizing restore point"
			if existingTask.Type == "cache-settings" || existingTask.Type == "cache-cleanup" {
				finalizingMessage = "Recording cache task result"
			}
			_ = r.addTaskEventIfChanged(store.TaskEventInput{
				TaskID:  completed.Payload.TaskID,
				Level:   "info",
				Reason:  "finalizing",
				Message: finalizingMessage,
				Payload: map[string]any{"velero": completed.Payload.Velero},
			})
			if existingTask.Type == "unregister" {
				if err := r.finishUnregisterTask(clusterID, existingTask); err != nil {
					_, _, _ = r.store.UpdateTaskStatus(store.TaskStatusInput{TaskID: existingTask.ID, Status: "failed", Progress: 95, ErrorCode: "PLATFORM_CLEANUP_FAILED", ErrorMessage: err.Error(), MarkDone: true})
					_ = r.store.AddTaskEvent(store.TaskEventInput{TaskID: existingTask.ID, Level: "error", Reason: "PLATFORM_CLEANUP_FAILED", Message: err.Error()})
					if completed.Payload.AckRequired {
						_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID, "PLATFORM_CLEANUP_FAILED", err.Error(), true)
					}
					return
				}
				_, _, _ = r.store.UpdateTaskStatus(store.TaskStatusInput{TaskID: existingTask.ID, Status: "succeeded", Progress: 100, Payload: patch, MarkDone: true})
				_ = r.store.AddTaskEvent(store.TaskEventInput{TaskID: existingTask.ID, Level: "info", Reason: "completed", Message: "cluster unregister completed"})
				if completed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID)
				}
				return
			}
			task, _, err := r.store.UpdateTaskStatus(store.TaskStatusInput{
				TaskID:   completed.Payload.TaskID,
				Status:   "succeeded",
				Progress: 100,
				Payload:  patch,
				MarkDone: true,
			})
			if err != nil {
				r.logger.Error("failed to complete task", "task_id", completed.Payload.TaskID, "error", err)
				if completed.Payload.AckRequired {
					_ = r.writeEventError(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID, "TASK_COMPLETE_FAILED", err.Error(), true)
				}
				return
			}
			_ = r.addTaskEventIfChanged(store.TaskEventInput{
				TaskID:  completed.Payload.TaskID,
				Level:   "info",
				Reason:  "completed",
				Message: completed.Payload.Message,
				Payload: map[string]any{"velero": completed.Payload.Velero},
			})
			if task.Type == "storage-sync" && taskPayloadBool(task.Payload, "reconfigureStorage") {
				r.markClusterStorageBindingReady(task)
				r.finishProtectionPlanStorageReconfigure(task)
			} else if task.Type == "storage-sync" {
				r.markClusterStorageBindingReady(task)
				r.continueProtectionPlanActivationAfterStorage(task)
			}
			if task.Type == "schedule-sync" && task.ProtectionPlanID != "" {
				status := "active"
				if r.hasTargetStorageWarning(task.ProtectionPlanID) {
					status = "active_with_warning"
				}
				if _, _, err := r.store.UpdateProtectionPlanStatus(task.ProtectionPlanID, status); err != nil {
					r.logger.Error("failed to mark protection plan active", "plan_id", task.ProtectionPlanID, "task_id", task.ID, "error", err)
				}
			}
			if task.Type == "retention-cleanup" {
				r.finishRetentionCleanupTask(task, completed.Payload.Velero)
			}
			if pendingCacheCleanup != nil && pendingCacheCleanup.Status == "queued" {
				cleanupTask := *pendingCacheCleanup
				r.startWorker(func() {
					r.dispatchComponentUpgrade(conn, cleanupTask, "Cache cleanup task dispatched to cluster agent")
				})
			}
			if completed.Payload.AckRequired {
				_ = r.writeEventAck(conn, clusterID, completed.AgentID, completed.MessageID, completed.Type, completed.Payload.TaskID, completed.Payload.CommandID)
			}
		case protocol.MessageAgentTaskFailed:
			var failed protocol.Message[protocol.TaskFailedPayload]
			if err := json.Unmarshal(data, &failed); err != nil {
				r.logger.Warn("failed to decode task failed", "cluster_id", clusterID, "error", err)
				return
			}
			if strings.TrimSpace(failed.Payload.TaskID) == "" {
				r.logger.Warn("ignored task failure without task id", "cluster_id", clusterID, "command_id", failed.Payload.CommandID)
				continue
			}
			errorMessage := detailedTaskFailureMessage(failed.Payload.Message, failed.Payload.Details)
			payloadPatch := taskFailurePayloadPatch(failed.Payload.Details)
			existingTask, _, lookupErr := r.findTaskByID(clusterID, failed.Payload.TaskID)
			if lookupErr != nil || existingTask.ID == "" || (failed.Payload.CommandID != "" && failed.Payload.CommandID != existingTask.CommandID) {
				if failed.Payload.AckRequired {
					_ = r.writeEventError(conn, clusterID, failed.AgentID, failed.MessageID, failed.Type, failed.Payload.TaskID, failed.Payload.CommandID, "TASK_IDENTITY_MISMATCH", "Failure does not match a task on this cluster.", false)
				}
				continue
			}
			if boolPayload(existingTask.Payload, "abortRequested") {
				if failed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, failed.AgentID, failed.MessageID, failed.Type, existingTask.ID, failed.Payload.CommandID)
				}
				continue
			}
			if existingTask.Type == "backup" && existingTask.Payload["backupResult"] != nil {
				if failed.Payload.AckRequired {
					_ = r.writeEventError(conn, clusterID, failed.AgentID, failed.MessageID, failed.Type, failed.Payload.TaskID, failed.Payload.CommandID, "BACKUP_RESULT_CONFLICT", "An accepted backup result cannot be replaced by a failure.", false)
				}
				continue
			}
			if lookupErr == nil && existingTask.Type == "backup" && isForceStoppedBackupTask(existingTask) {
				_ = r.store.AddTaskEvent(store.TaskEventInput{
					TaskID:  existingTask.ID,
					Level:   "warning",
					Reason:  failed.Payload.ErrorCode,
					Message: "Ignored backup failure because force stop is in progress or already completed.",
					Payload: failed.Payload.Details,
				})
				if failed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, failed.AgentID, failed.MessageID, failed.Type, failed.Payload.TaskID, failed.Payload.CommandID)
				}
				continue
			}
			if (existingTask.Type == "cache-settings" || existingTask.Type == "cache-cleanup") && isTerminalTaskStatus(existingTask.Status) {
				if failed.Payload.AckRequired {
					_ = r.writeEventAck(conn, clusterID, failed.AgentID, failed.MessageID, failed.Type, existingTask.ID, failed.Payload.CommandID)
				}
				continue
			}
			if existingTask.Type == "cache-settings" && existingTask.Payload["transition"] != nil {
				transition, restoreErr := cacheTaskTransition(existingTask)
				if restoreErr == nil {
					previousRaw, marshalErr := json.Marshal(transition.Previous)
					var previous store.ClusterCacheSettings
					restoreErr = marshalErr
					if restoreErr == nil {
						restoreErr = json.Unmarshal(previousRaw, &previous)
					}
					if restoreErr == nil {
						restoreErr = r.store.SaveClusterCacheSettings(clusterID, previous)
					}
				}
				if restoreErr != nil {
					if failed.Payload.AckRequired {
						_ = r.writeEventError(conn, clusterID, failed.AgentID, failed.MessageID, failed.Type, existingTask.ID, failed.Payload.CommandID, "CACHE_SETTINGS_ROLLBACK_SAVE_FAILED", restoreErr.Error(), true)
					}
					continue
				}
			}
			task, _, err := r.store.UpdateTaskStatus(store.TaskStatusInput{
				TaskID:       failed.Payload.TaskID,
				Status:       "failed",
				Progress:     0,
				ErrorCode:    failed.Payload.ErrorCode,
				ErrorMessage: errorMessage,
				Payload:      payloadPatch,
				MarkDone:     true,
			})
			if err != nil {
				r.logger.Error("failed to mark task failed", "task_id", failed.Payload.TaskID, "error", err)
				if failed.Payload.AckRequired {
					_ = r.writeEventError(conn, clusterID, failed.AgentID, failed.MessageID, failed.Type, failed.Payload.TaskID, failed.Payload.CommandID, "TASK_FAIL_UPDATE_FAILED", err.Error(), true)
				}
				return
			}
			_ = r.store.AddTaskEvent(store.TaskEventInput{
				TaskID:  failed.Payload.TaskID,
				Level:   "error",
				Reason:  failed.Payload.ErrorCode,
				Message: errorMessage,
				Payload: failed.Payload.Details,
			})
			if task.Type == "retention-cleanup" {
				r.markRetentionCleanupFailed(task, failed.Payload.Message)
			}
			if task.Type == "protection-cleanup" {
				r.markProtectionCleanupFailed(task, failed.Payload.Message)
			}
			if task.Type == "backup-cancel" {
				r.markBackupCancelFailed(task, failed.Payload.Message)
			}
			if task.Type == "task-abort" {
				r.markTaskAbortFailed(task, failed.Payload.Message)
			}
			if task.Type == "storage-sync" && task.ProtectionPlanID != "" {
				r.markClusterStorageBindingFailed(task, failed.Payload.ErrorCode, failed.Payload.Message)
				if r.retryStorageSyncTask(task, failed.Payload.Message) {
					if failed.Payload.AckRequired {
						_ = r.writeEventAck(conn, clusterID, failed.AgentID, failed.MessageID, failed.Type, failed.Payload.TaskID, failed.Payload.CommandID)
					}
					continue
				}
				if taskPayloadString(task.Payload, "activationRole") == "target" {
					r.finishTargetStorageSyncFailed(task)
				} else {
					if _, _, err := r.store.UpdateProtectionPlanStatus(task.ProtectionPlanID, "storage_failed"); err != nil {
						r.logger.Error("failed to mark protection plan storage failed", "plan_id", task.ProtectionPlanID, "task_id", task.ID, "error", err)
					}
				}
			} else if task.Type == "storage-sync" {
				r.markClusterStorageBindingFailed(task, failed.Payload.ErrorCode, failed.Payload.Message)
			}
			if task.Type == "schedule-sync" && task.ProtectionPlanID != "" {
				if _, _, err := r.store.UpdateProtectionPlanStatus(task.ProtectionPlanID, "schedule_failed"); err != nil {
					r.logger.Error("failed to mark protection plan schedule failed", "plan_id", task.ProtectionPlanID, "task_id", task.ID, "error", err)
				}
			}
			if failed.Payload.AckRequired {
				_ = r.writeEventAck(conn, clusterID, failed.AgentID, failed.MessageID, failed.Type, failed.Payload.TaskID, failed.Payload.CommandID)
			}
		default:
			r.logger.Warn("unsupported agent message", "cluster_id", clusterID, "type", meta.Type)
		}
	}
}

// Observation time survives agent restarts; the in-process sequence does not.
func staleSizeProgress(current map[string]any, incoming *protocol.SizeProgressV2) bool {
	observed := parseTimeFromAny(current["observedAt"])
	if !incoming.ObservedAt.IsZero() && !observed.IsZero() {
		return !incoming.ObservedAt.After(observed)
	}
	sequence := int64FromAny(current["sequence"])
	return sequence > 0 && incoming.Sequence > 0 && incoming.Sequence <= sequence
}
