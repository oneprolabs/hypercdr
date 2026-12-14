package wsclient

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"hypercdr-platform/agent/comm-agent/internal/kube"
	"hypercdr-platform/agent/comm-agent/pkg/protocol"
)

func (c *Client) executeStorageValidationTask(task protocol.TaskDispatchPayload) {
	if _, running := c.storageValidationRunning.LoadOrStore(task.TaskID, true); running {
		return
	}
	defer c.storageValidationRunning.Delete(task.TaskID)
	provider, ok := c.collector.(interface {
		StorageValidationReader() *kube.KubernetesClusterReader
	})
	if !ok || provider.StorageValidationReader() == nil || task.StorageValidation == nil {
		_ = c.sendTaskFailed(task, "STORAGE_VALIDATION_UNAVAILABLE", "Upgrade the communication Agent to enable storage validation")
		return
	}
	reader := provider.StorageValidationReader()
	if err := c.ledger.recordTask(task.TaskID, task.CommandID, "", task, taskLedgerObject{Kind: "StorageValidation", Name: task.TaskID}); err != nil {
		_ = c.sendTaskFailed(task, "STORAGE_VALIDATION_PERSIST_FAILED", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(c.taskContext(task), 30*time.Minute)
	defer cancel()
	if err := c.sendTaskAccepted(task); err != nil {
		return
	}
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	cleanupErr := reader.CleanupStorageValidationRun(cleanupCtx, task.TaskID)
	cleanupCancel()
	if cleanupErr != nil {
		_ = c.sendTaskFailed(task, "STORAGE_VALIDATION_RECOVERY_CLEANUP_FAILED", cleanupErr.Error())
		return
	}
	if selection := task.StorageValidation.Selection; selection != nil {
		c.executeSnapshotStorageCheck(ctx, task, reader)
		return
	}
	classes, err := reader.ReadStorageValidationClasses(ctx, c.cfg.Namespace)
	if err != nil {
		_ = c.sendTaskFailed(task, "STORAGE_DISCOVERY_FAILED", err.Error())
		return
	}
	results := []kube.StorageValidationResult{}
	payload := map[string]any{"kind": "StorageValidation", "classes": classes, "results": results}
	if task.StorageValidation.DiscoverOnly {
		_ = c.sendTaskCompleted(task, payload, "Storage classes discovered; no volumes were tested")
		return
	}
	selected := map[string]bool{}
	for _, name := range task.StorageValidation.StorageClasses {
		selected[name] = true
	}
	if task.StorageValidation.SourceOnly && len(selected) == 0 {
		_ = c.sendTaskFailed(task, "SOURCE_STORAGE_CLASS_REQUIRED", "Select at least one business storage class")
		return
	}
	if len(selected) == 0 {
		for _, class := range classes {
			if class.Usage == "business" {
				selected[class.Name] = true
			}
		}
	}
	known := map[string]bool{}
	for _, class := range classes {
		known[class.Name] = true
	}
	for name := range selected {
		if !known[name] {
			_ = c.sendTaskFailed(task, "STORAGE_CLASS_NOT_FOUND", "Selected storage class no longer exists: "+name)
			return
		}
	}
	for _, class := range classes {
		if !selected[class.Name] {
			continue
		}
		var result kube.StorageValidationResult
		if task.StorageValidation.SourceOnly {
			result = reader.ValidateSourceStorageClass(ctx, c.cfg.Namespace, class.Name, task.TaskID, c.cfg.AgentImage)
		} else {
			result = reader.ValidateStorageClass(ctx, c.cfg.Namespace, class.Name, task.TaskID, c.cfg.AgentImage)
		}
		results = append(results, result)
		payload["results"] = results
		_ = c.sendTaskProgress(task, payload, len(results)*100/len(selected), "Storage validation: "+class.Name+" "+result.Status)
		if ctx.Err() != nil {
			_ = c.sendTaskFailedWithDetails(task, "STORAGE_VALIDATION_TIMEOUT", ctx.Err().Error(), payload)
			return
		}
	}
	_ = c.sendTaskCompleted(task, payload, "Storage validation finished; review each class result")
}

func (c *Client) executeSnapshotStorageCheck(ctx context.Context, task protocol.TaskDispatchPayload, reader *kube.KubernetesClusterReader) {
	command := task.StorageValidation
	if !command.SourceOnly || command.DiscoverOnly || len(command.StorageClasses) != 1 {
		_ = c.sendTaskFailed(task, "SNAPSHOT_STORAGE_SELECTION_INVALID", "A source PVC and one storage class are required for a snapshot check")
		return
	}
	const kind = "StorageValidation"
	if command.Selection.DeleteStorageClass != "" {
		result, err := reader.DeleteSnapshotBackupStorage(ctx, command.StorageClasses[0], kube.SnapshotStorageSelection(*command.Selection))
		if err != nil {
			_ = c.sendTaskFailed(task, "BACKUP_STORAGE_CLASS_DELETE_FAILED", err.Error())
			return
		}
		_ = c.sendTaskCompleted(task, map[string]any{"kind": kind, "results": []kube.StorageValidationResult{result}}, "Backup StorageClass deleted")
		return
	}
	if command.Selection.NewTemporaryClass != "" {
		result, err := reader.CreateSnapshotBackupStorage(ctx, command.StorageClasses[0], kube.SnapshotStorageSelection(*command.Selection))
		if err != nil {
			_ = c.sendTaskFailed(task, "BACKUP_STORAGE_CLASS_CREATE_FAILED", err.Error())
			return
		}
		_ = c.sendTaskCompleted(task, map[string]any{"kind": kind, "results": []kube.StorageValidationResult{result}}, "Backup StorageClass created")
		return
	}
	result := reader.ValidateSnapshotStorage(ctx, c.cfg.Namespace, command.StorageClasses[0], task.TaskID, c.cfg.AgentImage, kube.SnapshotStorageSelection(*command.Selection), func(stage string, stages []kube.StorageValidationStage) {
		payload := map[string]any{"kind": kind, "currentStage": stage, "stages": stages}
		_ = c.sendTaskProgress(task, payload, 0, "Snapshot storage check: "+stage)
	})
	payload := map[string]any{"kind": kind, "results": []kube.StorageValidationResult{result}}
	if ctx.Err() != nil {
		_ = c.sendTaskFailedWithDetails(task, "STORAGE_VALIDATION_TIMEOUT", ctx.Err().Error(), payload)
		return
	}
	_ = c.sendTaskCompleted(task, payload, "Snapshot storage check finished")
}

func (c *Client) handleSnapshotStorageInventory(request protocol.Message[protocol.InventoryRequestPayload]) {
	provider, ok := c.collector.(interface {
		StorageValidationReader() *kube.KubernetesClusterReader
	})
	var reader *kube.KubernetesClusterReader
	if ok {
		reader = provider.StorageValidationReader()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var volumes []kube.NamedCapability
	var err error
	if reader == nil {
		err = fmt.Errorf("snapshot storage inventory unavailable")
	} else {
		volumes, err = reader.ReadSnapshotVolumePrerequisites(ctx, request.Payload.Namespace)
	}
	if err != nil {
		_ = c.sendMessageError(request.MessageID, protocol.MessagePlatformInventoryRequest, request.Payload.RequestID, "", "", "SNAPSHOT_STORAGE_INVENTORY_FAILED", err.Error(), true)
		return
	}
	namespace := request.Payload.Namespace
	capabilities := []protocol.NamedCapabilityInventory{{
		Type: "CSISnapshotNamespaceInventory", Name: namespace,
		Fields: map[string]string{"namespace": namespace, "complete": "true", "volumeCount": strconv.Itoa(len(volumes))},
	}}
	for _, volume := range volumes {
		capabilities = append(capabilities, protocol.NamedCapabilityInventory{Type: volume.Type, Name: volume.Name, Driver: volume.Driver, Fields: volume.Fields})
	}
	report := protocol.InventoryReportPayload{
		AckMessageID: request.MessageID, AckType: protocol.MessagePlatformInventoryRequest, RequestID: request.Payload.RequestID,
		Scope: request.Payload.Scope, Namespace: namespace, CollectedAt: time.Now().UTC(), Capabilities: capabilities,
	}
	_ = c.writeJSON(protocol.NewMessage(protocol.MessageKindResponse, protocol.MessageAgentInventoryReport, c.cfg.ClusterID, c.cfg.AgentID, report))
}
