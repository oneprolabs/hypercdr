package wsclient

import (
	"context"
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
