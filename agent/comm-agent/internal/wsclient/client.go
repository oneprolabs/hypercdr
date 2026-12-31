package wsclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"hypercdr-platform/agent/comm-agent/internal/config"
	"hypercdr-platform/agent/comm-agent/internal/executor"
	"hypercdr-platform/agent/comm-agent/internal/inventory"
	"hypercdr-platform/agent/comm-agent/internal/kube"
	"hypercdr-platform/agent/comm-agent/internal/velero"
	"hypercdr-platform/agent/comm-agent/pkg/protocol"

	"github.com/gorilla/websocket"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
)

const (
	backupStorageLocationCheckTimeout = 5 * time.Second
	backupStorageLocationRetryCount   = 3
	backupStorageLocationRetryDelay   = time.Second
	veleroCRDBundleMaxBytes           = 10 << 20
)

type Client struct {
	cacheUsage               cacheUsageObservation
	runtimeObservationMu     sync.RWMutex
	runtimeObservation       runtimeObservation
	runtimeRefresh           chan struct{}
	observedActiveBackup     atomic.Bool
	taskRunMu                sync.Mutex
	taskAborts               sync.Map
	taskRuns                 map[string]*abortableTaskRun
	taskRunsClosed           bool
	capacityMu               sync.Mutex
	cacheCleanupRunning      sync.Map
	cacheSettingsRunning     sync.Map
	storageValidationRunning sync.Map
	cacheConfigurationMu     sync.Mutex
	cfg                      config.Config
	logger                   *slog.Logger
	conn                     *websocket.Conn
	writeMu                  sync.Mutex
	collector                inventory.Collector
	outbox                   *eventOutbox
	ledger                   *taskLedger
	backupExec               executor.BackupExecutor
	restoreExec              executor.RestoreExecutor
	storageExec              executor.StorageExecutor
	statusReader             kube.ManifestStatusReader
	volumeReader             kube.VolumeProgressReader
	statsReader              kube.BackupObjectStatsReader
	backupReader             kube.VeleroBackupReader
	scheduleReader           kube.VeleroScheduleReader
	readiness                kube.RestoreReadinessReader
	imageMapper              kube.WorkloadImageMapper
	serviceMapper            kube.ServiceNodePortMapper
	applier                  kube.ManifestApplier
	deleteWaiter             kube.VeleroBackupDeletionWaiter
	contentReader            kube.BackupContentReader
	pvcValidator             kube.PVCAccessValidator
	uninstaller              kube.Uninstaller
	handover                 kube.ControlPlaneHandoverManager
	agentRuntime             interface {
		kube.AgentRuntimeReader
		kube.AgentUpgrader
		kube.VeleroRuntimeManager
		kube.ComponentLogCollector
	}
	inventoryMu           sync.RWMutex
	inventoryCollectionMu sync.Mutex
	lastInventory         inventory.Snapshot
	backupSamples         map[string][]volumeProgressSample
	backupEvents          map[string]string
	backupContextMu       sync.RWMutex
	backupPlanIDs         map[string]struct{}
	backupTaskIDs         map[string]struct{}
	backupCommandIDs      map[string]struct{}
	activeBackupMu        sync.Mutex
	activeBackupPlans     map[string]string
	activeDrills          atomic.Int64
	drillCacheMu          sync.RWMutex
	progressMu            sync.Mutex
	progressSequence      map[string]int64
}

type volumeProgressSample struct {
	bytesDone      int64
	observed       time.Time
	volumeEvidence map[string]kube.VolumeProgressItem
}

func New(cfg config.Config, logger *slog.Logger) *Client {
	return NewWithDependencies(cfg, logger, nil, nil)
}

func NewWithApplier(cfg config.Config, logger *slog.Logger, applier kube.ManifestApplier) *Client {
	return NewWithDependencies(cfg, logger, applier, nil)
}

func NewWithDependencies(cfg config.Config, logger *slog.Logger, applier kube.ManifestApplier, collector inventory.Collector) *Client {
	return NewWithRuntimeDependencies(cfg, logger, applier, collector, nil)
}

func NewWithRuntimeDependencies(cfg config.Config, logger *slog.Logger, applier kube.ManifestApplier, collector inventory.Collector, uninstaller kube.Uninstaller) *Client {
	if collector == nil {
		collector = inventory.NewStaticCollector(cfg)
	}
	statusReader, _ := applier.(kube.ManifestStatusReader)
	volumeReader, _ := applier.(kube.VolumeProgressReader)
	statsReader, _ := applier.(kube.BackupObjectStatsReader)
	backupReader, _ := applier.(kube.VeleroBackupReader)
	scheduleReader, _ := applier.(kube.VeleroScheduleReader)
	readiness, _ := applier.(kube.RestoreReadinessReader)
	imageMapper, _ := applier.(kube.WorkloadImageMapper)
	serviceMapper, _ := applier.(kube.ServiceNodePortMapper)
	deleteWaiter, _ := applier.(kube.VeleroBackupDeletionWaiter)
	contentReader, _ := applier.(kube.BackupContentReader)
	pvcValidator, _ := applier.(kube.PVCAccessValidator)
	outbox, err := newEventOutbox(cfg.StateDir)
	if err != nil && logger != nil {
		logger.Warn("failed to initialize event outbox; terminal events will not survive restart", "state_dir", cfg.StateDir, "error", err)
	}
	ledger, err := newTaskLedger(cfg.StateDir)
	if err != nil && logger != nil {
		logger.Warn("failed to initialize task ledger; velero event filtering will rely on in-memory context", "state_dir", cfg.StateDir, "error", err)
	}
	var agentRuntime interface {
		kube.AgentRuntimeReader
		kube.AgentUpgrader
		kube.VeleroRuntimeManager
		kube.ComponentLogCollector
		kube.RestoreDataPathFailureReader
	}
	if runtime, err := kube.NewKubernetesAgentRuntime(cfg.KubeconfigPath); err == nil {
		agentRuntime = runtime
	}
	var handover kube.ControlPlaneHandoverManager
	if manager, err := kube.NewKubernetesControlPlaneHandoverManager(cfg.KubeconfigPath); err == nil {
		handover = manager
	}
	return &Client{
		runtimeRefresh:    make(chan struct{}, 1),
		cfg:               cfg,
		logger:            logger,
		collector:         collector,
		outbox:            outbox,
		ledger:            ledger,
		statusReader:      statusReader,
		volumeReader:      volumeReader,
		statsReader:       statsReader,
		backupReader:      backupReader,
		scheduleReader:    scheduleReader,
		readiness:         readiness,
		imageMapper:       imageMapper,
		serviceMapper:     serviceMapper,
		applier:           applier,
		deleteWaiter:      deleteWaiter,
		contentReader:     contentReader,
		pvcValidator:      pvcValidator,
		uninstaller:       uninstaller,
		handover:          handover,
		agentRuntime:      agentRuntime,
		backupSamples:     map[string][]volumeProgressSample{},
		backupEvents:      map[string]string{},
		backupPlanIDs:     map[string]struct{}{},
		backupTaskIDs:     map[string]struct{}{},
		backupCommandIDs:  map[string]struct{}{},
		activeBackupPlans: map[string]string{},
		progressSequence:  map[string]int64{},
		backupExec: executor.NewBackupExecutor(executor.Config{
			Mode:           cfg.ExecutorMode,
			AgentNamespace: cfg.Namespace,
			Applier:        applier,
		}),
		restoreExec: executor.NewRestoreExecutor(executor.Config{
			Mode:           cfg.ExecutorMode,
			AgentNamespace: cfg.Namespace,
			Applier:        applier,
		}),
		storageExec: executor.NewStorageExecutor(executor.Config{
			Mode:           cfg.ExecutorMode,
			AgentNamespace: cfg.Namespace,
			Applier:        applier,
		}),
	}
}

func (c *Client) Register() (protocol.RegisterAcceptedPayload, error) {
	if c.cfg.AgentCredential == "" && c.cfg.InstallToken == "" {
		return protocol.RegisterAcceptedPayload{}, errors.New("HCDR_INSTALL_TOKEN or HCDR_AGENT_CREDENTIAL is required for registration")
	}
	if c.cfg.AgentCredential != "" && c.cfg.ClusterID == "" {
		return protocol.RegisterAcceptedPayload{}, errors.New("HCDR_CLUSTER_ID is required when HCDR_AGENT_CREDENTIAL is set")
	}
	clusterSummary := protocol.ClusterSummary{Name: c.cfg.ClusterName, ControlPlaneIP: c.cfg.ControlPlaneIP, KubeVersion: "unknown", ClusterType: c.cfg.ClusterType, CloudProvider: c.cfg.CloudProvider, CloudRegion: c.cfg.CloudRegion, CloudClusterID: c.cfg.CloudClusterID}
	// A fresh Enterprise registration needs an authoritative Worker Node count
	// before the platform can accept and persist its license consumption.
	if c.cfg.AgentCredential == "" && c.collector != nil {
		if snapshot, collectErr := c.collector.Collect(); collectErr != nil {
			if c.logger != nil {
				c.logger.Warn("failed to collect registration inventory", "error", collectErr)
			}
		} else {
			c.inventoryMu.Lock()
			c.lastInventory = snapshot
			c.inventoryMu.Unlock()
			clusterSummary = snapshot.Report.Cluster
			if clusterSummary.Name == "" {
				clusterSummary.Name = c.cfg.ClusterName
			}
			if clusterSummary.ControlPlaneIP == "" {
				clusterSummary.ControlPlaneIP = c.cfg.ControlPlaneIP
			}
			clusterSummary.ClusterType = c.cfg.ClusterType
			clusterSummary.CloudProvider = c.cfg.CloudProvider
			clusterSummary.CloudRegion = c.cfg.CloudRegion
			clusterSummary.CloudClusterID = c.cfg.CloudClusterID
		}
	}

	dialer, err := platformDialer(c.cfg)
	if err != nil {
		return protocol.RegisterAcceptedPayload{}, err
	}
	endpoints := orderedPlatformEndpoints(c.cfg)
	seenEndpoints := map[string]bool{}
	var conn *websocket.Conn
	var resp *http.Response
	for _, endpoint := range endpoints {
		endpoint = strings.TrimSpace(endpoint)
		if endpoint == "" || seenEndpoints[endpoint] {
			continue
		}
		seenEndpoints[endpoint] = true
		conn, resp, err = dialer.Dial(endpoint, http.Header{})
		if err == nil {
			pinPlatformEndpoint(&c.cfg, endpoint)
			break
		}
	}
	if err != nil {
		status := ""
		if resp != nil {
			status = resp.Status
		}
		c.logger.Error("websocket dial failed", "endpoint", c.cfg.PlatformEndpoint, "status", status, "error", err)
		return protocol.RegisterAcceptedPayload{}, err
	}
	c.conn = conn

	register := protocol.NewMessage(protocol.MessageKindRequest, protocol.MessageAgentRegister, c.cfg.ClusterID, c.cfg.AgentID, protocol.RegisterPayload{
		InstallToken:    c.cfg.InstallToken,
		AgentCredential: c.cfg.AgentCredential,
		Cluster:         clusterSummary,
		Agent: protocol.AgentSummary{
			Capabilities: c.agentCapabilities(),
			Version:      c.cfg.AgentVersion,
			Namespace:    c.cfg.Namespace,
			PodName:      c.cfg.PodName,
		},
		Velero: protocol.VeleroSummary{
			Installed: false,
			Status:    "unknown",
		},
	})

	if err := c.conn.WriteJSON(register); err != nil {
		return protocol.RegisterAcceptedPayload{}, err
	}

	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, data, err := c.conn.ReadMessage()
	if err != nil {
		return protocol.RegisterAcceptedPayload{}, err
	}
	_ = c.conn.SetReadDeadline(time.Time{})

	var meta struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return protocol.RegisterAcceptedPayload{}, err
	}

	switch meta.Type {
	case protocol.MessagePlatformRegisterAccepted:
		var accepted protocol.Message[protocol.RegisterAcceptedPayload]
		if err := json.Unmarshal(data, &accepted); err != nil {
			return protocol.RegisterAcceptedPayload{}, err
		}
		// The client owns a copy of Config. Keep the credential returned by an
		// install-token registration in that copy as well as in the Kubernetes
		// Secret persisted by main. Handover Prepare reads this runtime value to
		// build its rollback record; leaving it empty makes an automatic rollback
		// restart against Community without any credential.
		c.cfg.ClusterID = accepted.Payload.ClusterID
		c.cfg.AgentCredential = accepted.Payload.AgentCredential
		c.cfg.InstallToken = ""
		if preparer, ok := c.applier.(kube.ObjectStoragePreparer); ok {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if err := preparer.ConfigureOnDemandStorage(ctx, c.cfg.Namespace); err != nil {
					c.logger.Warn("on-demand storage configuration failed", "error", err)
				}
			}()
		}
		if settings := accepted.Payload.CacheSettings; settings != nil {
			go func() {
				c.cacheConfigurationMu.Lock()
				defer c.cacheConfigurationMu.Unlock()
				if c.cacheTransitionPending() {
					c.logger.Info("registration cache configuration deferred to transaction recovery")
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				if runtime, ok := c.agentRuntime.(interface {
					ConfigureCache(context.Context, string, string, string, string, bool, int, bool, int, bool) error
				}); ok {
					if err := runtime.ConfigureCache(ctx, settings.Namespace, settings.RootPath, settings.IndexPath, settings.DrillPath, settings.IndexEnabled, settings.IndexMaxGiB, settings.DrillEnabled, settings.DrillMaxGiB, false); err != nil {
						c.logger.Warn("cache settings not applied", "error", err)
					} else {
						c.logger.Info("cache settings applied", "indexEnabled", settings.IndexEnabled, "indexMaxGiB", settings.IndexMaxGiB, "drillEnabled", settings.DrillEnabled, "drillMaxGiB", settings.DrillMaxGiB)
					}
				}
			}()
		}
		return accepted.Payload, nil
	case protocol.MessagePlatformRegisterRejected:
		var rejected protocol.Message[protocol.RegisterRejectedPayload]
		if err := json.Unmarshal(data, &rejected); err != nil {
			return protocol.RegisterAcceptedPayload{}, err
		}
		return protocol.RegisterAcceptedPayload{}, errors.New(rejected.Payload.Reason + ": " + rejected.Payload.Message)
	default:
		return protocol.RegisterAcceptedPayload{}, errors.New("unexpected platform message type: " + meta.Type)
	}
}

func pinPlatformEndpoint(cfg *config.Config, endpoint string) {
	if cfg == nil {
		return
	}
	// Endpoint selection happens once per process. Keep the selected address as
	// the only reconnect candidate. The Kubernetes Secret and process
	// environment retain the full startup configuration, so a Pod restart runs
	// primary/fallback selection again.
	cfg.PlatformEndpoint = strings.TrimSpace(endpoint)
	cfg.PlatformPublicEndpoint = ""
	cfg.PlatformPrivateEndpoint = ""
}

func platformDialer(cfg config.Config) (*websocket.Dialer, error) {
	dialer := *websocket.DefaultDialer
	if cfg.PlatformTLSSkipVerify {
		dialer.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	} else if strings.TrimSpace(cfg.PlatformCAFile) != "" {
		pemData, readErr := os.ReadFile(cfg.PlatformCAFile)
		if readErr != nil {
			return nil, fmt.Errorf("read platform CA: %w", readErr)
		}
		roots, rootErr := x509.SystemCertPool()
		if rootErr != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pemData) {
			return nil, errors.New("platform CA file does not contain a valid certificate")
		}
		dialer.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &dialer, nil
}

func orderedPlatformEndpoints(cfg config.Config) []string {
	// PlatformEndpoint is the user-facing primary address. The public endpoint
	// is an optional fallback shared by every cluster provider. The legacy
	// private field remains last so existing installations continue to connect.
	values := []string{cfg.PlatformEndpoint, cfg.PlatformPublicEndpoint, cfg.PlatformPrivateEndpoint}
	seen := map[string]bool{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

// CheckPlatformConnectivity verifies the complete WebSocket and TLS handshake
// without registering or consuming an install token. Installers use it from a
// short-lived in-cluster Pod before creating formal Agent resources.
func CheckPlatformConnectivity(cfg config.Config) (string, error) {
	dialer, err := platformDialer(cfg)
	if err != nil {
		return "", err
	}
	dialer.HandshakeTimeout = 10 * time.Second
	var failures []string
	for _, endpoint := range orderedPlatformEndpoints(cfg) {
		conn, response, dialErr := dialer.Dial(endpoint, http.Header{})
		if dialErr == nil {
			_ = conn.Close()
			return endpoint, nil
		}
		status := ""
		if response != nil {
			status = response.Status
		}
		failures = append(failures, strings.TrimSpace(endpoint+" "+status+": "+dialErr.Error()))
	}
	if len(failures) == 0 {
		return "", errors.New("no platform endpoint is configured")
	}
	return "", fmt.Errorf("platform endpoints are unreachable: %s", strings.Join(failures, "; "))
}

func (c *Client) RunHeartbeat() error {
	if c.conn == nil {
		return errors.New("websocket is not connected")
	}
	defer c.conn.Close()
	defer c.stopTaskRuns()

	interval := c.cfg.HeartbeatInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}

	stopCh := make(chan os.Signal, 1)
	signal.Notify(stopCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(stopCh)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	inventoryInterval := c.cfg.InventoryInterval
	if inventoryInterval <= 0 {
		inventoryInterval = 5 * time.Minute
	}
	if _, supported := c.collector.(interface {
		CollectPeriodic() (inventory.Snapshot, error)
	}); supported && inventoryInterval > time.Minute {
		inventoryInterval = time.Minute
	}
	inventoryTicker := time.NewTicker(inventoryInterval)
	defer inventoryTicker.Stop()
	veleroTicker := time.NewTicker(5 * time.Second)
	defer veleroTicker.Stop()
	outboxTicker := time.NewTicker(30 * time.Second)
	defer outboxTicker.Stop()

	inventoryRequests := make(chan struct{}, 1)
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	defer stopWorkers()
	c.cacheUsage.mu.Lock()
	c.cacheUsage.ctx = workerCtx
	c.cacheUsage.mu.Unlock()
	go c.observeRuntime(workerCtx)
	go c.observeCacheUsage(workerCtx)
	go func() {
		initial := true
		for {
			select {
			case <-workerCtx.Done():
				return
			case <-inventoryRequests:
				if err := c.collectAndSendInventory(true, !initial); err != nil {
					c.logger.Warn("inventory collection unavailable; heartbeat remains independent", "error", err)
				} else {
					initial = false
				}
			}
		}
	}()
	inventoryRequests <- struct{}{}
	veleroRequests := make(chan struct{}, 1)
	veleroRequests <- struct{}{}
	go func() {
		lastObservation := time.Time{}
		for {
			select {
			case <-workerCtx.Done():
				return
			case <-veleroRequests:
				if !c.veleroObservationDue(lastObservation, time.Now()) {
					continue
				}
				lastObservation = time.Now()
				if err := c.sendVeleroBackupEvents(workerCtx); err != nil {
					c.logger.Warn("velero observation unavailable; heartbeat remains independent", "error", err)
				}
			}
		}
	}()

	if err := c.sendHeartbeat(false); err != nil {
		return err
	}
	c.resendPendingEvents()
	go c.recoverLedgerTasks()
	go c.reconcileCacheTasks(workerCtx)
	errCh := make(chan error, 1)
	go func() {
		errCh <- c.readMessages()
	}()

	for {
		select {
		case <-ticker.C:
			if err := c.sendHeartbeat(false); err != nil {
				return err
			}
		case <-inventoryTicker.C:
			select {
			case inventoryRequests <- struct{}{}:
			default:
			}
		case <-veleroTicker.C:
			select {
			case veleroRequests <- struct{}{}:
			default:
			}
		case <-outboxTicker.C:
			c.resendPendingEvents()
		case sig := <-stopCh:
			c.logger.Info("stop signal received", "signal", sig.String())
			return nil
		case err := <-errCh:
			return err
		}
	}
}

func (c *Client) readMessages() error {
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return err
		}
		var meta struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(data, &meta); err != nil {
			return err
		}
		if err := protocol.ValidateV1Message(data, protocol.PlatformToAgent, c.cfg.ClusterID); err != nil {
			if c.logger != nil {
				c.logger.Warn("rejected platform message envelope", "type", meta.Type, "error", err)
			}
			continue
		}
		switch meta.Type {
		case protocol.MessagePlatformTaskDispatch:
			var dispatch protocol.Message[protocol.TaskDispatchPayload]
			if err := json.Unmarshal(data, &dispatch); err != nil {
				return err
			}
			dispatch.Payload.RequestMessageID = dispatch.MessageID
			go c.executeTask(dispatch.Payload)
		case protocol.MessagePlatformInventoryRequest:
			var request protocol.Message[protocol.InventoryRequestPayload]
			if err := json.Unmarshal(data, &request); err != nil {
				return err
			}
			go c.handleInventoryRequest(request)
		case protocol.MessagePlatformLogRequest:
			var request protocol.Message[protocol.LogRequestPayload]
			if err := json.Unmarshal(data, &request); err != nil {
				return err
			}
			go c.handleLogRequest(request)
		case protocol.MessagePlatformBackupContentRequest:
			var request protocol.Message[protocol.BackupContentRequestPayload]
			if err := json.Unmarshal(data, &request); err != nil {
				return err
			}
			go c.handleBackupContentRequest(request)
		case protocol.MessagePlatformReadinessControl:
			var control protocol.Message[protocol.ReadinessControlPayload]
			if err := json.Unmarshal(data, &control); err != nil {
				return err
			}
			c.taskRunMu.Lock()
			if run := c.taskRuns[control.Payload.TaskID]; run != nil && control.Payload.SkipWaitForWorkloadReady {
				run.skipWorkloadReady.Store(true)
			}
			c.taskRunMu.Unlock()
			c.logger.Info("readiness wait control received", "task_id", control.Payload.TaskID, "skip", control.Payload.SkipWaitForWorkloadReady)
		case protocol.MessagePlatformTaskCancel:
			var request protocol.Message[protocol.TaskCancelPayload]
			if err := json.Unmarshal(data, &request); err != nil {
				return err
			}
			if err := c.sendMessageError(request.MessageID, protocol.MessagePlatformTaskCancel, "", request.Payload.TaskID, request.Payload.CommandID, "UNSUPPORTED_MESSAGE", "task cancellation is not implemented", false); err != nil {
				c.logger.Warn("failed to send task cancel unsupported response", "task_id", request.Payload.TaskID, "error", err)
			}
		case protocol.MessagePlatformEventAck:
			var ack protocol.Message[protocol.EventAckPayload]
			if err := json.Unmarshal(data, &ack); err != nil {
				return err
			}
			taskID, terminal, err := c.outbox.acknowledge(ack.Payload)
			if err != nil {
				c.logger.Error("failed to persist event acknowledgement", "message_id", ack.Payload.AckMessageID, "error", err)
				continue
			}
			if terminal {
				if err := c.ledger.markTerminalAcked(taskID); err != nil {
					c.logger.Error("failed to persist terminal result acknowledgement", "task_id", taskID, "error", err)
				}
			}
			c.logger.Info("platform acknowledged event", "ack_message_id", ack.Payload.AckMessageID, "ack_type", ack.Payload.AckType, "task_id", ack.Payload.TaskID)
		case protocol.MessagePlatformEventError:
			var eventError protocol.Message[protocol.EventErrorPayload]
			if err := json.Unmarshal(data, &eventError); err != nil {
				return err
			}
			if !eventError.Payload.Retryable {
				_ = c.outbox.remove(eventError.Payload.AckMessageID)
			}
			c.logger.Warn("platform rejected event", "ack_message_id", eventError.Payload.AckMessageID, "ack_type", eventError.Payload.AckType, "task_id", eventError.Payload.TaskID, "error_code", eventError.Payload.ErrorCode, "retryable", eventError.Payload.Retryable)
		default:
			c.logger.Info("platform message ignored", "type", meta.Type)
		}
	}
}

func (c *Client) handleLogRequest(request protocol.Message[protocol.LogRequestPayload]) {
	report := protocol.LogReportPayload{RequestID: request.Payload.RequestID, Component: request.Payload.Component, Entries: []protocol.LogEntry{}}
	if c.agentRuntime == nil {
		report.ErrorCode = "LOG_COLLECTION_UNAVAILABLE"
		report.Message = "Kubernetes log collector is unavailable"
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		entries, truncated, err := c.agentRuntime.CollectComponentLogs(ctx, c.cfg.Namespace, request.Payload.Component, request.Payload.Since, request.Payload.TailLines)
		if err != nil {
			report.ErrorCode = "LOG_COLLECTION_FAILED"
			report.Message = err.Error()
		} else {
			report.Truncated = truncated
			for _, entry := range entries {
				report.Entries = append(report.Entries, protocol.LogEntry{Timestamp: entry.Timestamp, Level: inferLogLevel(entry.Message), Component: request.Payload.Component, Pod: entry.Pod, Node: entry.Node, Message: entry.Message})
			}
		}
	}
	message := protocol.NewMessage(protocol.MessageKindResponse, protocol.MessageAgentLogReport, c.cfg.ClusterID, c.cfg.AgentID, report)
	if err := c.writeJSON(message); err != nil {
		c.logger.Warn("failed to send component log report", "request_id", request.Payload.RequestID, "component", request.Payload.Component, "error", err)
	}
}

func (c *Client) handleBackupContentRequest(request protocol.Message[protocol.BackupContentRequestPayload]) {
	report := protocol.BackupContentReportPayload{RequestID: request.Payload.RequestID, Resources: []protocol.BackupResourceSummary{}}
	if c.contentReader == nil {
		report.ErrorCode = "BACKUP_CONTENTS_UNAVAILABLE"
		report.Message = "Backup contents reader is unavailable on this cluster agent."
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		resources, truncated, err := c.contentReader.ReadVeleroBackupContents(ctx, request.Payload.VeleroNamespace, request.Payload.VeleroBackupName, 5000)
		if err != nil {
			report.ErrorCode = "BACKUP_CONTENTS_READ_FAILED"
			report.Message = err.Error()
		} else {
			report.Truncated = truncated
			for _, item := range resources {
				ports := make([]protocol.BackupServicePortSummary, 0, len(item.ServicePorts))
				for _, port := range item.ServicePorts {
					ports = append(ports, protocol.BackupServicePortSummary{Name: port.Name, Port: port.Port, Protocol: port.Protocol, NodePort: port.NodePort})
				}
				report.Resources = append(report.Resources, protocol.BackupResourceSummary{APIVersion: item.APIVersion, Kind: item.Kind, Namespace: item.Namespace, Name: item.Name, Group: item.Group, Resource: item.Resource, ClusterScoped: item.ClusterScoped, Images: item.Images, StorageClasses: item.StorageClasses, ServicePorts: ports})
			}
		}
	}
	message := protocol.NewMessage(protocol.MessageKindResponse, protocol.MessageAgentBackupContentReport, c.cfg.ClusterID, c.cfg.AgentID, report)
	if err := c.writeJSON(message); err != nil {
		c.logger.Warn("failed to send backup contents report", "request_id", request.Payload.RequestID, "error", err)
	}
}

func inferLogLevel(message string) string {
	lower := strings.ToLower(message)
	if strings.Contains(lower, `"level":"error"`) || strings.Contains(lower, " error ") {
		return "error"
	}
	if strings.Contains(lower, `"level":"warn"`) || strings.Contains(lower, " warning ") {
		return "warning"
	}
	if strings.Contains(lower, `"level":"debug"`) {
		return "debug"
	}
	return "info"
}

func (c *Client) handleInventoryRequest(request protocol.Message[protocol.InventoryRequestPayload]) {
	if request.Payload.Scope == protocol.SnapshotStorageInventoryScope {
		c.handleSnapshotStorageInventory(request)
		return
	}
	if request.Payload.Scope == "backup-temporary-cleanup" {
		if err := c.retryTemporaryBackupCleanup(request.Payload.VeleroBackupName, request.Payload.BackupTaskID); err != nil {
			_ = c.sendMessageError(request.MessageID, protocol.MessagePlatformInventoryRequest, request.Payload.RequestID, "", "", "TEMPORARY_CLEANUP_REQUEST_FAILED", err.Error(), true)
			return
		}
	}
	if request.Payload.Scope == "cache-usage" {
		c.handleCacheUsageRequest(request)
		return
	}
	c.inventoryCollectionMu.Lock()
	defer c.inventoryCollectionMu.Unlock()
	var snapshot inventory.Snapshot
	var err error
	if request.Payload.Scope == "capabilities" {
		if collector, ok := c.collector.(inventory.CapabilityCollector); ok {
			snapshot, err = collector.CollectCapabilities(request.Payload.Namespace)
		} else {
			snapshot, err = c.collector.Collect()
		}
	} else {
		snapshot, err = c.collector.Collect()
	}
	if err != nil {
		if writeErr := c.sendMessageError(request.MessageID, protocol.MessagePlatformInventoryRequest, request.Payload.RequestID, "", "", "INVENTORY_COLLECT_FAILED", err.Error(), true); writeErr != nil {
			c.logger.Warn("failed to send inventory request error response", "request_id", request.Payload.RequestID, "error", writeErr)
		}
		return
	}
	report := snapshot.Report
	report.AckRequired = false
	report.AckMessageID = request.MessageID
	report.AckType = protocol.MessagePlatformInventoryRequest
	report.RequestID = request.Payload.RequestID
	report.Scope = request.Payload.Scope
	if report.Scope == "" {
		report.Scope = "summary"
	}
	report.Reason = request.Payload.Reason
	report.Namespace = request.Payload.Namespace
	report.Velero.RecentBackups = c.filterInventoryBackups(report.Velero.RecentBackups)
	c.inventoryMu.Lock()
	c.lastInventory = snapshot
	c.inventoryMu.Unlock()
	message := protocol.NewMessage(protocol.MessageKindResponse, protocol.MessageAgentInventoryReport, c.cfg.ClusterID, c.cfg.AgentID, report)
	if err := c.writeJSON(message); err != nil {
		c.logger.Warn("failed to send inventory request response", "request_id", request.Payload.RequestID, "error", err)
		return
	}
	c.logger.Info("inventory request responded",
		"request_id", request.Payload.RequestID,
		"scope", report.Scope,
		"namespace", report.Namespace,
		"inventory_hash", report.InventoryHash,
	)
}

func (c *Client) sendMessageError(ackMessageID string, ackType string, requestID string, taskID string, commandID string, code string, text string, retryable bool) error {
	message := protocol.NewMessage(protocol.MessageKindResponse, protocol.MessageAgentMessageError, c.cfg.ClusterID, c.cfg.AgentID, protocol.MessageErrorPayload{
		AckMessageID: ackMessageID,
		AckType:      ackType,
		RequestID:    requestID,
		TaskID:       taskID,
		CommandID:    commandID,
		ErrorCode:    code,
		Message:      text,
		Retryable:    retryable,
	})
	return c.writeJSON(message)
}

func (c *Client) resendPendingEvents() {
	for _, raw := range c.outbox.list() {
		if err := c.writeRawJSON(raw); err != nil {
			c.logger.Warn("failed to resend pending event", "error", err)
			return
		}
	}
}

func (c *Client) recoverLedgerTasks() {
	c.recoverCacheTasks()
	if c.statusReader == nil {
		return
	}
	c.recoverObservedTasks(false)
}

func (c *Client) reconcileCacheTasks(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.recoverCacheTasks()
			if c.statusReader != nil {
				c.recoverObservedTasks(true)
			}
		}
	}
}

func (c *Client) recoverCacheTasks() {
	for _, record := range c.ledger.recoverableRecords() {
		if (record.Type != "cache-cleanup" && record.Type != "cache-settings" && record.Type != "storage-validation") || c.outbox.hasTask(record.TaskID) {
			continue
		}
		var task protocol.TaskDispatchPayload
		if err := json.Unmarshal(record.Task, &task); err != nil {
			c.logger.Warn("failed to decode cleanup ledger task", "task_id", record.TaskID, "error", err)
			continue
		}
		if task.Type == "storage-validation" {
			go c.executeTask(task)
		} else if task.Type == "cache-settings" {
			if task.CacheSettings != nil && task.CacheSettings.Transition != nil {
				go c.executeCacheSettingsTask(task)
			}
		} else {
			go c.executeCacheCleanupTask(task)
		}
	}
}

func (c *Client) recoverObservedTasks(pendingSubmissionsOnly bool) {
	for _, record := range c.ledger.recoverableRecords() {
		if pendingSubmissionsOnly && !record.SubmissionPending {
			continue
		}
		if c.outbox.hasTask(record.TaskID) {
			continue
		}
		var task protocol.TaskDispatchPayload
		if err := json.Unmarshal(record.Task, &task); err != nil {
			c.logger.Warn("failed to decode ledger task", "task_id", record.TaskID, "error", err)
			continue
		}
		object := kube.AppliedObject{
			APIVersion: record.Object.APIVersion,
			Kind:       record.Object.Kind,
			Namespace:  record.Object.Namespace,
			Name:       record.Object.Name,
		}
		c.logger.Info("recovering ledger task observation", "task_id", task.TaskID, "type", task.Type, "kind", object.Kind, "name", object.Name)
		switch task.Type {
		case "backup":
			c.markBackupContext(task)
			go c.runAbortableTask(task, func() {
				if requiresCoordinatedBackup(task) {
					_ = c.sendTaskFailed(task, "CONSISTENCY_EXECUTION_UNAVAILABLE", "legacy application coordination is no longer supported; reconfigure the protection plan for CSI snapshots")
					return
				}
				c.pollVeleroStatus(task, object, manifestPayload(object.Kind, object.Name, object.Namespace), backupStatusResult)
			})
		case "restore", "drill", "takeover":
			go c.runAbortableTask(task, func() {
				if record.SubmissionPending {
					resume, err := c.reconcileRestoreSubmission(task, object)
					if resume {
						c.executeTaskBody(task)
						return
					}
					if err != nil {
						c.logger.Warn("cannot reconcile pending restore submission", "task_id", task.TaskID, "error", err)
						return
					}
				}
				c.pollRestoreStatus(task, object, manifestPayload(object.Kind, object.Name, object.Namespace))
			})
		case "protection-cleanup", "retention-cleanup":
			go c.executeTask(task)
		default:
			c.logger.Info("ledger task type is not recoverable by status polling", "task_id", task.TaskID, "type", task.Type)
		}
	}
	if pendingSubmissionsOnly {
		return
	}
	for _, record := range c.ledger.cleanupPendingRecords() {
		var task protocol.TaskDispatchPayload
		if err := json.Unmarshal(record.Task, &task); err != nil {
			c.logger.Warn("failed to decode pending Drill cleanup task", "task_id", record.TaskID, "error", err)
			continue
		}
		if task.Type != "drill" {
			continue
		}
		object := kube.AppliedObject{
			APIVersion: record.Object.APIVersion,
			Kind:       record.Object.Kind,
			Namespace:  record.Object.Namespace,
			Name:       record.Object.Name,
		}
		c.logger.Info("resuming persisted failed Drill cleanup", "task_id", task.TaskID, "restore", object.Name)
		go c.finishFailedDrillCleanup(task, object)
	}
}

func (c *Client) reconcileRestoreSubmission(task protocol.TaskDispatchPayload, object kube.AppliedObject) (bool, error) {
	checkCtx, cancel := context.WithTimeout(c.taskContext(task), 10*time.Second)
	defer cancel()
	_, err := c.statusReader.GetManifestStatus(checkCtx, object)
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, c.ledger.markSubmitted(task.TaskID)
}

func (c *Client) executeTaskBody(task protocol.TaskDispatchPayload) {
	if strings.TrimSpace(task.TaskID) == "" {
		c.logger.Error("rejected task dispatch without task id", "type", task.Type, "command_id", task.CommandID)
		_ = c.sendTaskFailed(task, "TASK_ID_REQUIRED", "platform task dispatch is missing task id")
		return
	}
	c.logger.Info("task received", "task_id", task.TaskID, "type", task.Type, "command_id", task.CommandID)
	switch task.Type {
	case "task-abort":
		c.executeTaskAbort(task)
	case "storage-validation":
		c.executeStorageValidationTask(task)
	case "plan-capacity":
		c.executePlanCapacityTask(task)
	case "cache-settings":
		c.executeCacheSettingsTask(task)
	case "cache-cleanup":
		c.executeCacheCleanupTask(task)
	case "backup":
		c.executeBackupTask(task)
	case "backup-cancel":
		c.executeBackupCancelTask(task)
	case "restore", "drill", "takeover":
		if task.Type == "drill" {
			c.drillCacheMu.RLock()
			defer c.drillCacheMu.RUnlock()
			c.activeDrills.Add(1)
			defer c.activeDrills.Add(-1)
		}
		c.executeRestoreTask(task)
	case "storage-sync":
		c.executeStorageSyncTask(task)
	case "schedule-sync":
		c.executeScheduleSyncTask(task)
	case "retention-cleanup":
		c.executeRetentionCleanupTask(task)
	case "protection-cleanup":
		c.executeProtectionCleanupTask(task)
	case "agent-upgrade":
		c.executeAgentUpgradeTask(task)
	case "velero-upgrade":
		c.executeVeleroUpgradeTask(task)
	case "unregister":
		c.executeUnregisterTask(task)
	case "control-plane-handover":
		c.executeControlPlaneHandoverTask(task)
	default:
		_ = c.sendTaskFailed(task, "TASK_UNSUPPORTED", "unsupported task type: "+task.Type)
	}
}

func (c *Client) executeScheduleSyncTask(task protocol.TaskDispatchPayload) {
	if task.ScheduleSync == nil {
		_ = c.sendTaskFailed(task, "SCHEDULE_SYNC_COMMAND_INVALID", "schedule sync command is required")
		return
	}
	if c.applier == nil {
		_ = c.sendTaskFailed(task, "SCHEDULE_APPLIER_UNAVAILABLE", "Kubernetes manifest applier is not configured")
		return
	}
	if strings.EqualFold(c.cfg.BackupBackend, "oadp") {
		if err := validateOADPFullSchedule(*task.ScheduleSync); err != nil {
			_ = c.sendTaskFailed(task, "OADP_FULL_BACKUP_REQUIRED", err.Error())
			return
		}
	}
	manifest, err := velero.BuildScheduleManifest(velero.ScheduleBuildInput{
		TaskID: task.TaskID, CommandID: task.CommandID, SourceClusterID: c.cfg.ClusterID,
		AgentNamespace: c.cfg.Namespace, Command: *task.ScheduleSync,
	})
	if err != nil {
		_ = c.sendTaskFailed(task, "SCHEDULE_MANIFEST_INVALID", err.Error())
		return
	}
	raw, err := kube.ManifestFromStruct(manifest)
	if err != nil {
		_ = c.sendTaskFailed(task, "SCHEDULE_MANIFEST_INVALID", err.Error())
		return
	}
	if err := c.sendTaskAccepted(task); err != nil {
		c.logger.Error("failed to send schedule sync accepted", "task_id", task.TaskID, "error", err)
		return
	}
	object, err := c.applier.ApplyManifest(c.taskContext(task), raw)
	if err != nil {
		_ = c.sendTaskFailed(task, "SCHEDULE_SUBMIT_FAILED", err.Error())
		return
	}
	if err := c.sendTaskCompleted(task, manifestPayload(object.Kind, object.Name, object.Namespace), "Velero schedule synchronized"); err != nil {
		c.logger.Error("failed to send schedule sync completed", "task_id", task.TaskID, "error", err)
	}
}

func validateOADPFullSchedule(command protocol.ScheduleSyncCommand) error {
	mode := strings.ToLower(strings.TrimSpace(command.ResourceSelection.Mode))
	if (mode != "" && mode != "all") || len(command.IncludedResources) > 0 || strings.TrimSpace(command.LabelSelector) != "" || len(command.Selector.MatchLabels) > 0 || len(command.Selector.MatchExpressions) > 0 || len(command.ExcludeResources) > 0 {
		return errors.New("OpenShift phase one supports full backups only; resource and label filters are not supported")
	}
	return nil
}

func (c *Client) executeControlPlaneHandoverTask(task protocol.TaskDispatchPayload) {
	command := task.ControlPlaneHandover
	if command == nil || strings.TrimSpace(command.MigrationID) == "" {
		_ = c.sendTaskFailed(task, "HANDOVER_COMMAND_INVALID", "control-plane handover command and migration ID are required")
		return
	}
	if c.handover == nil {
		_ = c.sendTaskFailed(task, "HANDOVER_MANAGER_NOT_CONFIGURED", "control-plane handover manager is not configured")
		return
	}
	if err := c.sendTaskAccepted(task); err != nil {
		return
	}
	_ = c.sendTaskProgress(task, map[string]any{"kind": "ControlPlaneHandover", "migrationId": command.MigrationID, "action": command.Action}, 30, "control-plane handover accepted")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var err error
	switch command.Action {
	case "prepare":
		err = c.handover.Prepare(ctx, kube.ControlPlaneHandoverInput{
			MigrationID: command.MigrationID, Namespace: c.cfg.Namespace,
			PreviousEndpoint: c.cfg.PlatformEndpoint, PreviousClusterID: c.cfg.ClusterID,
			PreviousCredential: c.cfg.AgentCredential, TargetEndpoint: command.TargetEndpoint,
			TargetInstallToken: command.TargetInstallToken, RollbackDeadline: command.RollbackDeadline,
		})
	case "confirm":
		err = c.handover.Confirm(ctx, c.cfg.Namespace, command.MigrationID)
	case "rollback":
		err = c.handover.Rollback(ctx, c.cfg.Namespace, command.MigrationID)
	case "commit":
		err = c.handover.Commit(ctx, c.cfg.Namespace, command.MigrationID)
	case "cleanup":
		err = c.handover.Cleanup(ctx, c.cfg.Namespace, command.MigrationID)
	default:
		err = fmt.Errorf("unsupported handover action %q", command.Action)
	}
	if err != nil {
		_ = c.sendTaskFailedWithDetails(task, "CONTROL_PLANE_HANDOVER_FAILED", "control-plane handover action failed", map[string]any{"action": command.Action, "migrationId": command.MigrationID, "error": err.Error()})
		return
	}
	_ = c.sendTaskCompleted(task, map[string]any{"kind": "ControlPlaneHandover", "migrationId": command.MigrationID, "action": command.Action}, "control-plane handover action completed")
}

func (c *Client) executeAgentUpgradeTask(task protocol.TaskDispatchPayload) {
	if task.AgentUpgrade == nil {
		_ = c.sendTaskFailed(task, "AGENT_UPGRADE_COMMAND_INVALID", "agent upgrade command is required")
		return
	}
	if err := c.sendTaskAccepted(task); err != nil {
		c.logger.Error("failed to send task accepted", "task_id", task.TaskID, "error", err)
		return
	}
	if c.agentRuntime == nil {
		_ = c.sendTaskFailed(task, "AGENT_UPGRADER_NOT_CONFIGURED", "agent upgrader is not configured")
		return
	}
	command := task.AgentUpgrade
	namespace := command.Namespace
	if namespace == "" {
		namespace = c.cfg.Namespace
	}
	if namespace == "" {
		namespace = "hypercdr-agent"
	}
	deploymentName := command.DeploymentName
	if deploymentName == "" {
		deploymentName = "hypercdr-comm-agent"
	}
	containerName := command.ContainerName
	if containerName == "" {
		containerName = "comm-agent"
	}
	if err := c.sendTaskProgress(task, map[string]any{
		"kind":       "AgentUpgrade",
		"name":       deploymentName,
		"namespace":  namespace,
		"image":      command.Image,
		"targetHash": command.ExpectedDigest,
	}, 20, "agent upgrade accepted; updating deployment"); err != nil {
		c.logger.Error("failed to send agent upgrade progress", "task_id", task.TaskID, "error", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.agentRuntime.UpgradeAgent(ctx, kube.AgentUpgradeOptions{
		Namespace:         namespace,
		DeploymentName:    deploymentName,
		ContainerName:     containerName,
		Image:             command.Image,
		Version:           command.Version,
		RolloutAnnotation: command.RolloutAnnotation,
	}); err != nil {
		c.logger.Error("agent upgrade failed", "task_id", task.TaskID, "error", err)
		_ = c.sendTaskFailedWithDetails(task, "AGENT_UPGRADE_FAILED", "agent deployment update failed", map[string]any{
			"error":      err.Error(),
			"namespace":  namespace,
			"deployment": deploymentName,
			"image":      command.Image,
		})
		return
	}
	_ = c.sendTaskProgress(task, map[string]any{
		"kind":      "AgentUpgrade",
		"name":      deploymentName,
		"namespace": namespace,
		"image":     command.Image,
	}, 80, "agent deployment updated; waiting for reconnect")
	_ = c.sendTaskCompleted(task, map[string]any{
		"kind":           "AgentUpgrade",
		"name":           deploymentName,
		"namespace":      namespace,
		"image":          command.Image,
		"expectedDigest": command.ExpectedDigest,
	}, "agent deployment upgrade submitted")
}

func (c *Client) executeVeleroUpgradeTask(task protocol.TaskDispatchPayload) {
	if task.VeleroUpgrade == nil {
		_ = c.sendTaskFailed(task, "VELERO_UPGRADE_COMMAND_INVALID", "velero upgrade command is required")
		return
	}
	if err := c.sendTaskAccepted(task); err != nil {
		return
	}
	if c.agentRuntime == nil {
		_ = c.sendTaskFailed(task, "VELERO_UPGRADER_NOT_CONFIGURED", "velero upgrader is not configured")
		return
	}
	command := task.VeleroUpgrade
	if command.OADP {
		_ = c.sendTaskProgress(task, map[string]any{"kind": "OADPUpgrade", "catalogImage": command.CatalogImage}, 15, "OADP upgrade accepted; updating the qualified OLM catalog")
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		if err := c.agentRuntime.UpgradeOADP(ctx, kube.OADPUpgradeOptions{Namespace: command.Namespace, CatalogImage: command.CatalogImage, Package: command.OADPPackage, Channel: command.OADPChannel, TargetCSV: command.OADPTargetCSV}); err != nil {
			_ = c.sendTaskFailedWithDetails(task, "OADP_UPGRADE_FAILED", "OADP Operator upgrade failed", map[string]any{"error": err.Error(), "catalogImage": command.CatalogImage})
			return
		}
		_ = c.sendTaskCompleted(task, map[string]any{"kind": "OADPUpgrade", "image": command.Image, "expectedDigest": command.ExpectedDigest}, "OADP Operator, Velero, and node-agent rollout completed; waiting for heartbeat verification")
		return
	}
	_ = c.sendTaskProgress(task, map[string]any{"kind": "VeleroUpgrade", "image": command.Image}, 15, "velero upgrade accepted; updating server and node agents")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	namespace := command.Namespace
	if namespace == "" {
		namespace = c.cfg.Namespace
	}
	if err := c.agentRuntime.PrepareVeleroUpgrade(ctx, namespace); err != nil {
		_ = c.sendTaskFailedWithDetails(task, "VELERO_UPGRADE_PERMISSION_FAILED", "failed to prepare Velero upgrade permissions", map[string]any{"error": err.Error()})
		return
	}
	if command.CRDsURL != "" {
		_ = c.sendTaskProgress(task, map[string]any{"kind": "VeleroUpgrade", "image": command.Image}, 20, "applying Velero CRDs")
		if err := c.applyVeleroCRDs(ctx, command.CRDsURL); err != nil {
			_ = c.sendTaskFailedWithDetails(task, "VELERO_CRD_UPGRADE_FAILED", "failed to apply Velero CRDs", map[string]any{"error": err.Error(), "crdsUrl": command.CRDsURL})
			return
		}
	}
	if err := c.agentRuntime.UpgradeVelero(ctx, kube.VeleroUpgradeOptions{
		Namespace: command.Namespace, Image: command.Image, DeploymentName: command.DeploymentName, DaemonSetName: command.DaemonSetName,
		AWSPluginImage: command.AWSPluginImage, AzurePluginImage: command.AzurePluginImage, GCPPluginImage: command.GCPPluginImage,
		ConcurrentBackups: command.ConcurrentBackups, NodeAgentConcurrency: command.NodeAgentConcurrency,
		PrepareQueueLength: command.PrepareQueueLength, CacheStorageClass: command.CacheStorageClass,
		CacheResidentThresholdMB: command.CacheResidentThresholdMB, CacheLimitMB: command.CacheLimitMB,
	}); err != nil {
		_ = c.sendTaskFailedWithDetails(task, "VELERO_UPGRADE_FAILED", "velero rollout failed", map[string]any{"error": err.Error(), "image": command.Image})
		return
	}
	_ = c.sendTaskProgress(task, map[string]any{"kind": "VeleroUpgrade", "image": command.Image}, 85, "velero server and all scheduled node agents are ready; verifying image digest")
	_ = c.sendTaskCompleted(task, map[string]any{"kind": "VeleroUpgrade", "image": command.Image, "expectedDigest": command.ExpectedDigest}, "velero rollout completed; waiting for heartbeat verification")
}

func (c *Client) applyVeleroCRDs(ctx context.Context, rawURL string) error {
	if c.applier == nil {
		return errors.New("manifest applier is not configured")
	}
	target, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return fmt.Errorf("invalid Velero CRD URL %q", rawURL)
	}
	platform, err := url.Parse(c.cfg.PlatformEndpoint)
	if err != nil || platform.Host == "" || (platform.Scheme != "ws" && platform.Scheme != "wss") {
		return errors.New("invalid platform endpoint for Velero CRD download")
	}
	if target.Path == "/assets/velero/v1.18.2/crds.yaml" && target.RawQuery == "" && target.Fragment == "" && target.User == nil {
		target.Host = platform.Host
		target.Scheme = "https"
		if platform.Scheme == "ws" {
			target.Scheme = "http"
		}
	} else if !strings.EqualFold(target.Host, platform.Host) {
		return fmt.Errorf("Velero CRD URL host %q does not match platform host %q", target.Host, platform.Host)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if c.cfg.PlatformTLSSkipVerify {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec -- follows the configured platform TLS policy
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return err
	}
	response, err := (&http.Client{Timeout: 30 * time.Second, Transport: transport, CheckRedirect: func(next *http.Request, previous []*http.Request) error {
		if !strings.EqualFold(next.URL.Host, target.Host) || next.URL.Scheme != target.Scheme {
			return errors.New("Velero CRD redirect must remain on the connected platform origin")
		}
		if len(previous) >= 10 {
			return errors.New("too many Velero CRD redirects")
		}
		return nil
	}}).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("download Velero CRDs: %s", response.Status)
	}
	bundle, err := io.ReadAll(io.LimitReader(response.Body, veleroCRDBundleMaxBytes+1))
	if err != nil {
		return fmt.Errorf("read Velero CRD bundle: %w", err)
	}
	if len(bundle) > veleroCRDBundleMaxBytes {
		return fmt.Errorf("Velero CRD bundle exceeds %d bytes", veleroCRDBundleMaxBytes)
	}
	decoder := k8syaml.NewYAMLOrJSONDecoder(bytes.NewReader(bundle), 4096)
	applied := 0
	for {
		var manifest kube.Manifest
		if err := decoder.Decode(&manifest); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
		if len(manifest) == 0 {
			continue
		}
		object, err := kube.ObjectFromManifest(manifest)
		if err != nil {
			return err
		}
		if object.APIVersion != "apiextensions.k8s.io/v1" || object.Kind != "CustomResourceDefinition" {
			return fmt.Errorf("unexpected object %s/%s in Velero CRD bundle", object.APIVersion, object.Kind)
		}
		if _, err := c.applier.ApplyManifest(ctx, manifest); err != nil {
			return fmt.Errorf("apply Velero CRD %s: %w", object.Name, err)
		}
		applied++
	}
	if applied == 0 {
		return errors.New("Velero CRD bundle is empty")
	}
	return nil
}

func (c *Client) executeUnregisterTask(task protocol.TaskDispatchPayload) {
	if task.Unregister == nil {
		_ = c.sendTaskFailed(task, "UNREGISTER_COMMAND_INVALID", "unregister command is required")
		return
	}
	if err := c.sendTaskAccepted(task); err != nil {
		c.logger.Error("failed to send task accepted", "task_id", task.TaskID, "error", err)
		return
	}
	if err := c.sendTaskProgress(task, map[string]any{
		"kind":      "Unregister",
		"name":      c.cfg.ClusterID,
		"namespace": task.Unregister.Namespace,
	}, 40, "agent unregister acknowledged; cluster-side cleanup is starting"); err != nil {
		c.logger.Error("failed to send unregister progress", "task_id", task.TaskID, "error", err)
		return
	}
	if c.uninstaller == nil {
		_ = c.sendTaskFailed(task, "UNINSTALLER_NOT_CONFIGURED", "cluster-side uninstaller is not configured")
		return
	}
	ctx := context.Background()
	if err := c.uninstaller.Uninstall(ctx, kube.UninstallOptions{
		Namespace:       task.Unregister.Namespace,
		DeleteVelero:    task.Unregister.DeleteVelero,
		DeleteNamespace: task.Unregister.DeleteNamespace,
		Progress: func(stage, message string) {
			progress := map[string]int{"velero_resources_cleaning": 50, "external_rbac_cleaning": 65, "velero_crd_check": 75, "namespace_deleting": 85}[stage]
			if progress == 0 {
				progress = 50
			}
			if err := c.sendTaskProgress(task, map[string]any{"kind": "Unregister", "namespace": task.Unregister.Namespace, "stage": stage}, progress, message); err != nil {
				c.logger.Warn("failed to send unregister stage progress", "task_id", task.TaskID, "stage", stage, "error", err)
			}
		},
	}); err != nil {
		c.logger.Error("cluster-side unregister cleanup failed", "task_id", task.TaskID, "error", err)
		_ = c.sendTaskFailedWithDetails(task, "UNREGISTER_CLEANUP_FAILED", "cluster-side cleanup failed", map[string]any{
			"error":     err.Error(),
			"namespace": task.Unregister.Namespace,
		})
		return
	}
	if err := c.sendTaskCompleted(task, map[string]any{
		"kind":            "Unregister",
		"name":            c.cfg.ClusterID,
		"namespace":       task.Unregister.Namespace,
		"deleteVelero":    task.Unregister.DeleteVelero,
		"deleteNamespace": task.Unregister.DeleteNamespace,
	}, "cluster-side cleanup request completed"); err != nil {
		c.logger.Error("failed to send unregister completed", "task_id", task.TaskID, "error", err)
		return
	}
	c.logger.Info("cluster-side unregister cleanup completed", "namespace", task.Unregister.Namespace)
}

func (c *Client) executeBackupTask(task protocol.TaskDispatchPayload) {
	if task.Backup == nil {
		_ = c.sendTaskFailed(task, "BACKUP_COMMAND_INVALID", "backup command is required")
		return
	}
	if requiresCoordinatedBackup(task) {
		_ = c.sendTaskFailed(task, "CONSISTENCY_EXECUTION_UNAVAILABLE", "application stop/freeze coordination is no longer supported; explicitly reconfigure the protection plan to use CSI snapshots")
		return
	}
	if strings.EqualFold(c.cfg.BackupBackend, "oadp") {
		if err := validateOADPFullBackup(*task.Backup); err != nil {
			_ = c.sendTaskFailed(task, "OADP_FULL_BACKUP_REQUIRED", err.Error())
			return
		}
		if c.pvcValidator == nil {
			_ = c.sendTaskFailed(task, "OADP_RWO_CHECK_UNAVAILABLE", "OADP backup requires the PVC access-mode preflight")
			return
		}
		namespaces := task.Backup.SourceNamespaces
		if len(namespaces) == 0 && task.Backup.SourceNamespace != "" {
			namespaces = []string{task.Backup.SourceNamespace}
		}
		if err := c.pvcValidator.RequireRWO(c.taskContext(task), namespaces); err != nil {
			_ = c.sendTaskFailedWithDetails(task, "OADP_UNSUPPORTED_PVC_ACCESS_MODE", err.Error(), map[string]any{"supportedAccessMode": "ReadWriteOnce"})
			return
		}
	}
	releasePlan, ok := c.acquireBackupPlan(task)
	if !ok {
		return
	}
	defer releasePlan()
	if preparer, ok := c.applier.(kube.ObjectStoragePreparer); ok {
		if err := preparer.PrepareObjectStorage(c.taskContext(task), c.cfg.Namespace, task.Backup.StorageRepo, ""); err != nil {
			_ = c.sendTaskFailed(task, "STORAGE_PREFLIGHT_FAILED", err.Error())
			return
		}
	}
	if err := c.waitForBackupStorageLocation(c.taskContext(task), task.Backup.StorageRepo, storagePreflightWait(task.Deadline)); err != nil {
		_ = c.sendTaskFailedWithDetails(task, "BSL_NOT_READY", err.Error(), map[string]any{
			"storageRepo": task.Backup.StorageRepo,
		})
		return
	}
	manifest, err := c.backupExec.BuildBackupManifest(task)
	if err != nil {
		_ = c.sendTaskFailed(task, "BACKUP_MANIFEST_INVALID", err.Error())
		return
	}
	c.markBackupContext(task)
	ensureSourceClusterLabel(manifest.Metadata.Labels, c.cfg.ClusterID)
	if err := c.ledger.recordTask(task.TaskID, task.CommandID, backupTaskPlanID(task), task, taskLedgerObject{
		APIVersion: manifest.APIVersion,
		Kind:       manifest.Kind,
		Namespace:  manifest.Metadata.Namespace,
		Name:       manifest.Metadata.Name,
	}); err != nil {
		_ = c.sendTaskFailed(task, "LOCAL_LEDGER_WRITE_FAILED", "failed to persist task before accepting: "+err.Error())
		return
	}

	if err := c.sendTaskAccepted(task); err != nil {
		c.logger.Error("failed to send task accepted", "task_id", task.TaskID, "error", err)
		return
	}
	if existing, ok, err := c.findConflictingActiveBackup(c.taskContext(task), task, manifest); err != nil {
		_ = c.sendTaskFailedWithDetails(task, "BACKUP_CONFLICT_CHECK_FAILED", err.Error(), map[string]any{
			"namespace": task.Backup.SourceNamespace,
			"planId":    task.Backup.PlanID,
		})
		return
	} else if ok {
		_ = c.sendVeleroBackupEvent(existing)
		_ = c.sendTaskFailedWithDetails(task, "BACKUP_ALREADY_RUNNING", "A backup is already running for this protection plan.", map[string]any{
			"backupName": existing.Name,
			"phase":      existing.Phase,
			"startedAt":  existing.StartedAt,
			"planId":     task.Backup.PlanID,
		})
		return
	}
	if err := c.submitBackupWithConfirmation(c.taskContext(task), manifest); err != nil {
		_ = c.sendTaskFailed(task, "BACKUP_SUBMIT_FAILED", err.Error())
		return
	}
	if c.statusReader != nil {
		c.pollVeleroStatus(task, kube.AppliedObject{
			APIVersion: manifest.APIVersion,
			Kind:       manifest.Kind,
			Namespace:  manifest.Metadata.Namespace,
			Name:       manifest.Metadata.Name,
		}, backupVeleroPayload(manifest, true), backupStatusResult)
		return
	}
	steps := []struct {
		progress int
		message  string
	}{
		{15, "backup command accepted"},
		{45, "Backup operation prepared."},
		{75, "backup data transfer running"},
	}
	for _, step := range steps {
		if !c.waitTaskDelay(task, 500*time.Millisecond) {
			return
		}
		if err := c.sendTaskProgress(task, backupVeleroPayload(manifest, step.progress >= 45), step.progress, step.message); err != nil {
			c.logger.Error("failed to send task progress", "task_id", task.TaskID, "error", err)
			return
		}
	}
	if !c.waitTaskDelay(task, 500*time.Millisecond) {
		return
	}
	if err := c.sendTaskCompleted(task, backupVeleroPayload(manifest, true), "backup dry-run completed"); err != nil {
		c.logger.Error("failed to send task completed", "task_id", task.TaskID, "error", err)
		return
	}
}

func validateOADPFullBackup(command protocol.BackupCommand) error {
	mode := strings.ToLower(strings.TrimSpace(command.ResourceSelection.Mode))
	filtered := mode != "" && mode != "all"
	filtered = filtered || len(command.ResourceSelection.NamespaceScoped) > 0 || len(command.ResourceSelection.ClusterScoped) > 0
	filtered = filtered || len(command.IncludedResources) > 0 || len(command.ExcludedResources) > 0
	filtered = filtered || len(command.LabelSelector.MatchLabels) > 0 || len(command.LabelSelector.MatchExpressions) > 0
	if filtered {
		return errors.New("OpenShift phase one supports full backups only; resource and label filters are not supported")
	}
	return nil
}

func (c *Client) executeBackupCancelTask(task protocol.TaskDispatchPayload) {
	if task.BackupCancel == nil {
		_ = c.sendTaskFailed(task, "BACKUP_CANCEL_COMMAND_INVALID", "backup cancel command is required")
		return
	}
	if c.applier == nil {
		_ = c.sendTaskFailed(task, "BACKUP_CANCEL_APPLIER_UNAVAILABLE", "kubernetes manifest applier is not configured")
		return
	}
	if err := c.sendTaskAccepted(task); err != nil {
		c.logger.Error("failed to send backup cancel accepted", "task_id", task.TaskID, "error", err)
		return
	}
	backupName := strings.TrimSpace(task.BackupCancel.VeleroBackupName)
	if backupName == "" {
		found, ok, err := c.findActiveBackupNameForCancel(context.Background(), task.BackupCancel.PlanID)
		if err != nil {
			_ = c.sendTaskFailedWithDetails(task, "BACKUP_CANCEL_LOOKUP_FAILED", err.Error(), map[string]any{
				"planId":       task.BackupCancel.PlanID,
				"targetTaskId": task.BackupCancel.TargetTaskID,
			})
			return
		}
		if ok {
			backupName = found
		}
	}
	if backupName == "" {
		if err := c.sendTaskCompleted(task, map[string]any{
			"kind":          "BackupCancel",
			"targetTaskId":  task.BackupCancel.TargetTaskID,
			"planId":        task.BackupCancel.PlanID,
			"backupMissing": true,
			"deleted":       false,
		}, "sync force stop completed; no active Velero backup was found"); err != nil {
			c.logger.Error("failed to send backup cancel completed", "task_id", task.TaskID, "error", err)
		}
		return
	}
	namespace := c.cfg.Namespace
	manifest, err := velero.BuildDeleteBackupRequestManifest(namespace, backupName)
	if err != nil {
		_ = c.sendTaskFailed(task, "BACKUP_CANCEL_MANIFEST_INVALID", err.Error())
		return
	}
	raw, err := kube.ManifestFromStruct(manifest)
	if err != nil {
		_ = c.sendTaskFailed(task, "BACKUP_CANCEL_MANIFEST_INVALID", err.Error())
		return
	}
	if err := c.sendTaskProgress(task, map[string]any{
		"kind":         "DeleteBackupRequest",
		"name":         manifest.Metadata.Name,
		"namespace":    manifest.Metadata.Namespace,
		"backupName":   backupName,
		"targetTaskId": task.BackupCancel.TargetTaskID,
	}, 30, "submitting Velero backup delete request"); err != nil {
		c.logger.Error("failed to send backup cancel progress", "task_id", task.TaskID, "error", err)
		return
	}
	if _, err := c.applier.ApplyManifest(context.Background(), raw); err != nil {
		_ = c.sendTaskFailedWithDetails(task, "BACKUP_CANCEL_SUBMIT_FAILED", err.Error(), map[string]any{
			"backupName":   backupName,
			"targetTaskId": task.BackupCancel.TargetTaskID,
		})
		return
	}
	if c.deleteWaiter != nil {
		if err := c.sendTaskProgress(task, map[string]any{
			"kind":         "DeleteBackupRequest",
			"name":         manifest.Metadata.Name,
			"namespace":    manifest.Metadata.Namespace,
			"backupName":   backupName,
			"targetTaskId": task.BackupCancel.TargetTaskID,
		}, 70, "waiting for Velero backup deletion"); err != nil {
			c.logger.Error("failed to send backup cancel progress", "task_id", task.TaskID, "error", err)
			return
		}
		if err := c.deleteWaiter.WaitForVeleroBackupDeleted(context.Background(), namespace, backupName, 10*time.Minute); err != nil {
			_ = c.sendTaskFailedWithDetails(task, "BACKUP_CANCEL_DELETE_FAILED", err.Error(), map[string]any{
				"backupName":   backupName,
				"targetTaskId": task.BackupCancel.TargetTaskID,
			})
			return
		}
	}
	c.releaseActiveBackupPlanForCancel(task.BackupCancel.PlanID, task.BackupCancel.TargetTaskID)
	if err := c.sendTaskCompleted(task, map[string]any{
		"kind":          "BackupCancel",
		"targetTaskId":  task.BackupCancel.TargetTaskID,
		"planId":        task.BackupCancel.PlanID,
		"backupName":    backupName,
		"deleteRequest": manifest.Metadata.Name,
		"deleted":       true,
	}, "sync force stop completed"); err != nil {
		c.logger.Error("failed to send backup cancel completed", "task_id", task.TaskID, "error", err)
	}
}

func (c *Client) releaseActiveBackupPlanForCancel(planID string, targetTaskID string) {
	planID = strings.TrimSpace(planID)
	if planID == "" || targetTaskID == "" {
		return
	}
	c.activeBackupMu.Lock()
	defer c.activeBackupMu.Unlock()
	if c.activeBackupPlans[planID] == targetTaskID {
		delete(c.activeBackupPlans, planID)
	}
}

func (c *Client) acquireBackupPlan(task protocol.TaskDispatchPayload) (func(), bool) {
	planID := backupTaskPlanID(task)
	if planID == "" {
		return func() {}, true
	}
	c.activeBackupMu.Lock()
	if runningTaskID := c.activeBackupPlans[planID]; runningTaskID != "" && runningTaskID != task.TaskID {
		c.activeBackupMu.Unlock()
		_ = c.sendTaskFailedWithDetails(task, "BACKUP_ALREADY_RUNNING", "A backup is already running for this protection plan.", map[string]any{
			"planId":        planID,
			"runningTaskId": runningTaskID,
		})
		return nil, false
	}
	c.activeBackupPlans[planID] = task.TaskID
	c.activeBackupMu.Unlock()
	return func() {
		c.activeBackupMu.Lock()
		if c.activeBackupPlans[planID] == task.TaskID {
			delete(c.activeBackupPlans, planID)
		}
		c.activeBackupMu.Unlock()
	}, true
}

func (c *Client) submitBackupWithConfirmation(ctx context.Context, manifest velero.BackupManifest) error {
	object := kube.AppliedObject{
		APIVersion: manifest.APIVersion,
		Kind:       manifest.Kind,
		Namespace:  manifest.Metadata.Namespace,
		Name:       manifest.Metadata.Name,
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := c.backupExec.SubmitBackup(ctx, manifest); err == nil {
			return nil
		} else {
			lastErr = err
			if c.backupManifestExists(ctx, object) {
				c.logger.Warn("backup submit returned error but Backup CR exists; continuing status polling", "backup", object.Name, "error", err)
				return nil
			}
			if !isUncertainKubernetesSubmitError(err) && attempt == 0 {
				return err
			}
		}
		for i := 0; i < 4; i++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(i+1) * time.Second):
			}
			if c.backupManifestExists(ctx, object) {
				c.logger.Warn("Backup CR appeared after submit error; continuing status polling", "backup", object.Name, "error", lastErr)
				return nil
			}
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("backup submit failed")
}

func (c *Client) backupManifestExists(ctx context.Context, object kube.AppliedObject) bool {
	if c.statusReader == nil {
		return false
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := c.statusReader.GetManifestStatus(checkCtx, object)
	return err == nil
}

func isUncertainKubernetesSubmitError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	needles := []string{
		"etcdserver: request timed out",
		"request timed out",
		"resource quota evaluation timed out",
		"context deadline exceeded",
		"connect: connection refused",
		"http2: server sent goaway",
		"unexpected eof",
		"timeout",
		"temporarily unavailable",
		"connection reset",
	}
	for _, needle := range needles {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func (c *Client) executeRestoreTask(task protocol.TaskDispatchPayload) {
	if task.Restore == nil {
		_ = c.sendTaskFailed(task, "RESTORE_COMMAND_INVALID", "restore command is required")
		return
	}
	if strings.EqualFold(c.cfg.BackupBackend, "oadp") {
		if err := validateOADPFullRestore(*task.Restore); err != nil {
			_ = c.sendTaskFailed(task, "OADP_FULL_RESTORE_REQUIRED", err.Error())
			return
		}
	}
	if preparer, ok := c.applier.(kube.ObjectStoragePreparer); ok {
		if err := preparer.PrepareObjectStorage(c.taskContext(task), c.cfg.Namespace, task.Restore.StorageRepo, task.Restore.VeleroBackupName); err != nil {
			_ = c.sendTaskFailed(task, "STORAGE_PREFLIGHT_FAILED", err.Error())
			return
		}
	}
	if err := c.waitForBackupStorageLocation(c.taskContext(task), task.Restore.StorageRepo, storagePreflightWait(task.Deadline)); err != nil {
		_ = c.sendTaskFailedWithDetails(task, "BSL_NOT_READY", err.Error(), map[string]any{
			"storageRepo": task.Restore.StorageRepo,
		})
		return
	}
	manifest, err := c.restoreExec.BuildRestoreManifest(task)
	if err != nil {
		_ = c.sendTaskFailed(task, "RESTORE_MANIFEST_INVALID", err.Error())
		return
	}
	if err := c.ledger.recordTask(task.TaskID, task.CommandID, "", task, taskLedgerObject{
		APIVersion: manifest.APIVersion,
		Kind:       manifest.Kind,
		Namespace:  manifest.Metadata.Namespace,
		Name:       manifest.Metadata.Name,
	}); err != nil {
		_ = c.sendTaskFailed(task, "LOCAL_LEDGER_WRITE_FAILED", "failed to persist task before accepting: "+err.Error())
		return
	}

	if err := c.sendTaskAccepted(task); err != nil {
		c.logger.Error("failed to send task accepted", "task_id", task.TaskID, "error", err)
		return
	}
	if preflighter, ok := c.agentRuntime.(kube.RestoreCachePreflighter); ok {
		preflightCtx, cancel := context.WithTimeout(c.taskContext(task), 10*time.Second)
		cache, preflightErr := preflighter.PreflightRestoreCache(preflightCtx, manifest.Metadata.Namespace)
		cancel()
		if preflightErr != nil {
			_ = c.sendTaskFailedWithDetails(task, "RESTORE_CACHE_PREFLIGHT_FAILED", preflightErr.Error(), map[string]any{
				"cacheEnabled": cache.Enabled, "cacheStorageClass": cache.StorageClass,
			})
			return
		}
		_ = c.sendTaskProgress(task, map[string]any{
			"restoreCache": map[string]any{
				"enabled": cache.Enabled, "usable": cache.Usable, "storageClass": cache.StorageClass,
				"residentThresholdMB": cache.ResidentThresholdMB, "cacheLimitMB": cache.CacheLimitMB,
			},
		}, 0, cache.Message)
	}
	if c.statusReader != nil {
		manifest.RecordNamespaceOwnership = func(proof protocol.RecoveryNamespaceOwnership) error {
			if err := c.ledger.recordNamespaceOwnership(task.TaskID, proof); err != nil {
				return err
			}
			return c.sendTaskProgress(task, map[string]any{"namespaceOwnership": c.ledger.recoveryNamespaceOwnership(task.TaskID)}, 0, "Target namespace ownership recorded")
		}
	}
	identity := restoreVeleroPayload(manifest, false)
	identity["storageLocation"] = task.Restore.StorageRepo
	if err := c.sendTaskProgress(task, identity, 0, "Velero restore identity recorded."); err != nil {
		_ = c.sendTaskFailed(task, "RESTORE_IDENTITY_REPORT_FAILED", err.Error())
		return
	}
	if err := c.restoreExec.SubmitRestore(c.taskContext(task), manifest); err != nil {
		_ = c.sendTaskFailed(task, restoreSubmitErrorCode(err), err.Error())
		return
	}
	if err := c.ledger.markSubmitted(task.TaskID); err != nil {
		c.logger.Warn("failed to persist restore submission; continuing observation", "task_id", task.TaskID, "error", err)
	}
	if c.statusReader != nil {
		payload := restoreVeleroPayload(manifest, true)
		payload["storageLocation"] = task.Restore.StorageRepo
		c.pollRestoreStatus(task, kube.AppliedObject{
			APIVersion: manifest.APIVersion,
			Kind:       manifest.Kind,
			Namespace:  manifest.Metadata.Namespace,
			Name:       manifest.Metadata.Name,
		}, payload)
		return
	}
	steps := []struct {
		prepared bool
		message  string
	}{
		{false, task.Type + " command accepted"},
		{true, "Restore operation prepared."},
		{true, task.Type + " resources running"},
	}
	for _, step := range steps {
		if !c.waitTaskDelay(task, 500*time.Millisecond) {
			return
		}
		if err := c.sendTaskProgress(task, restoreVeleroPayload(manifest, step.prepared), 0, step.message); err != nil {
			c.logger.Error("failed to send task progress", "task_id", task.TaskID, "error", err)
			return
		}
	}
	if !c.waitTaskDelay(task, 500*time.Millisecond) {
		return
	}
	if err := c.sendTaskCompleted(task, restoreVeleroPayload(manifest, true), task.Type+" dry-run completed"); err != nil {
		c.logger.Error("failed to send task completed", "task_id", task.TaskID, "error", err)
		return
	}
}

func validateOADPFullRestore(command protocol.RestoreCommand) error {
	artifactMode := strings.ToLower(strings.TrimSpace(command.ArtifactMode))
	restoreMode := strings.ToLower(strings.TrimSpace(command.RestoreMode))
	if (artifactMode != "" && artifactMode != "all") || (restoreMode != "" && restoreMode != "full") || len(command.IncludedResources) > 0 || len(command.ExcludedResources) > 0 {
		return errors.New("OpenShift phase one supports full Drill restores only; artifact and resource filters are not supported")
	}
	return nil
}

func restoreSubmitErrorCode(err error) string {
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "timed out waiting for stale restore state to be deleted") {
		return "RESTORE_STALE_STATE_CLEANUP_TIMEOUT"
	}
	return "RESTORE_SUBMIT_FAILED"
}

func (c *Client) executeStorageSyncTask(task protocol.TaskDispatchPayload) {
	if task.StorageSync == nil {
		_ = c.sendTaskFailed(task, "STORAGE_SYNC_COMMAND_INVALID", "storage sync command is required")
		return
	}
	if strings.EqualFold(c.cfg.BackupBackend, "oadp") && !isOADPS3StorageType(task.StorageSync.Type) {
		_ = c.sendTaskFailed(task, "OADP_STORAGE_TYPE_UNSUPPORTED", "OpenShift phase one supports only S3-compatible object storage")
		return
	}
	manifests, err := c.storageExec.BuildStorageManifests(task)
	if err != nil {
		_ = c.sendTaskFailed(task, "BSL_MANIFEST_INVALID", err.Error())
		return
	}

	if err := c.sendTaskAccepted(task); err != nil {
		c.logger.Error("failed to send task accepted", "task_id", task.TaskID, "error", err)
		return
	}
	if err := c.storageExec.SubmitStorage(c.taskContext(task), manifests); err != nil {
		_ = c.sendTaskFailed(task, "BSL_SUBMIT_FAILED", err.Error())
		return
	}
	if c.statusReader != nil {
		bsl := manifests.BackupStorageLocation
		c.pollVeleroStatus(task, kube.AppliedObject{
			APIVersion: bsl.APIVersion,
			Kind:       bsl.Kind,
			Namespace:  bsl.Metadata.Namespace,
			Name:       bsl.Metadata.Name,
		}, storageVeleroPayload(bsl, true), storageStatusResult)
		return
	}
	steps := []struct {
		progress int
		message  string
	}{
		{25, "storage repository sync accepted"},
		{60, "velero backup storage location manifest generated"},
	}
	for _, step := range steps {
		if !c.waitTaskDelay(task, 500*time.Millisecond) {
			return
		}
		if err := c.sendTaskProgress(task, storageVeleroPayload(manifests.BackupStorageLocation, step.progress >= 60), step.progress, step.message); err != nil {
			c.logger.Error("failed to send task progress", "task_id", task.TaskID, "error", err)
			return
		}
	}
	if !c.waitTaskDelay(task, 500*time.Millisecond) {
		return
	}
	if err := c.sendTaskCompleted(task, storageVeleroPayload(manifests.BackupStorageLocation, true), "storage repository sync dry-run completed"); err != nil {
		c.logger.Error("failed to send task completed", "task_id", task.TaskID, "error", err)
		return
	}
}

func isOADPS3StorageType(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "aws", "s3", "s3-compatible", "s3 compatible":
		return true
	default:
		return false
	}
}

func (c *Client) executeRetentionCleanupTask(task protocol.TaskDispatchPayload) {
	if task.RetentionCleanup == nil {
		_ = c.sendTaskFailed(task, "RETENTION_CLEANUP_COMMAND_INVALID", "retention cleanup command is required")
		return
	}
	if c.applier == nil {
		_ = c.sendTaskFailed(task, "RETENTION_APPLIER_UNAVAILABLE", "kubernetes manifest applier is not configured")
		return
	}
	if err := c.sendTaskAccepted(task); err != nil {
		c.logger.Error("failed to send task accepted", "task_id", task.TaskID, "error", err)
		return
	}
	deleted := []string{}
	for _, point := range task.RetentionCleanup.RestorePoints {
		namespace := point.Namespace
		if namespace == "" {
			namespace = c.cfg.Namespace
		}
		manifest, err := velero.BuildDeleteBackupRequestManifest(namespace, point.VeleroBackupName)
		if err != nil {
			_ = c.sendTaskFailed(task, "RETENTION_DELETE_MANIFEST_INVALID", err.Error())
			return
		}
		raw, err := kube.ManifestFromStruct(manifest)
		if err != nil {
			_ = c.sendTaskFailed(task, "RETENTION_DELETE_MANIFEST_INVALID", err.Error())
			return
		}
		if _, err := c.applier.ApplyManifest(c.taskContext(task), raw); err != nil {
			_ = c.sendTaskFailedWithDetails(task, "RETENTION_DELETE_SUBMIT_FAILED", err.Error(), map[string]any{
				"restorePointId": point.ID,
				"backupName":     point.VeleroBackupName,
			})
			return
		}
		if c.deleteWaiter != nil {
			if err := c.deleteWaiter.WaitForVeleroBackupDeleted(c.taskContext(task), namespace, point.VeleroBackupName, 10*time.Minute); err != nil {
				_ = c.sendTaskFailedWithDetails(task, "RETENTION_DELETE_FAILED", err.Error(), map[string]any{
					"restorePointId": point.ID,
					"backupName":     point.VeleroBackupName,
				})
				return
			}
		}
		deleted = append(deleted, point.ID)
		if err := c.sendTaskProgress(task, map[string]any{
			"kind":      "DeleteBackupRequest",
			"name":      manifest.Metadata.Name,
			"namespace": manifest.Metadata.Namespace,
			"deleted":   deleted,
		}, retentionCleanupProgress(len(deleted), len(task.RetentionCleanup.RestorePoints)), "retention cleanup deleting expired restore points"); err != nil {
			c.logger.Error("failed to send retention cleanup progress", "task_id", task.TaskID, "error", err)
			return
		}
	}
	if err := c.sendTaskCompleted(task, map[string]any{
		"kind":    "RetentionCleanup",
		"planId":  task.RetentionCleanup.PlanID,
		"deleted": deleted,
	}, "retention cleanup completed"); err != nil {
		c.logger.Error("failed to send retention cleanup completed", "task_id", task.TaskID, "error", err)
	}
}

func (c *Client) executeProtectionCleanupTask(task protocol.TaskDispatchPayload) {
	if task.ProtectionCleanup == nil {
		_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_COMMAND_INVALID", "protection cleanup command is required")
		return
	}
	if c.applier == nil {
		_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_APPLIER_UNAVAILABLE", "kubernetes manifest applier is not configured")
		return
	}
	deleter, ok := c.applier.(kube.ObjectDeleter)
	if !ok {
		_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_DELETER_UNAVAILABLE", "kubernetes object deleter is not configured")
		return
	}
	cleaner, _ := c.applier.(kube.VeleroProtectionCleaner)
	if task.ProtectionCleanup.Force && cleaner == nil {
		_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_CLEANER_UNAVAILABLE", "force cleanup requires the Kubernetes protection resource cleaner")
		return
	}
	if err := c.sendTaskAccepted(task); err != nil {
		c.logger.Error("failed to send task accepted", "task_id", task.TaskID, "error", err)
		return
	}
	namespace := task.ProtectionCleanup.Namespace
	if namespace == "" {
		namespace = c.cfg.Namespace
	}
	mode := strings.TrimSpace(task.ProtectionCleanup.CleanupMode)
	if mode == "" {
		mode = "source"
	}
	if !slices.Contains([]string{"source", "target", "drill", "takeover"}, mode) {
		_ = c.sendTaskFailed(task, "CLEANUP_MODE_UNSUPPORTED", "unsupported cleanup mode")
		return
	}
	cleanupWarnings := []string{}
	skipRemoteCleanup := false
	ignoreRemoteError := func(operation string, err error) bool {
		if !task.ProtectionCleanup.Force || !kube.IsObjectStorageCleanupError(err) {
			return false
		}
		cleanupWarnings = append(cleanupWarnings, operation+": "+err.Error())
		return true
	}
	if mode == "source" && task.ProtectionCleanup.StorageRepo != "" && task.ProtectionCleanup.CleanupObjectStorage {
		if checker, ok := c.applier.(interface {
			CheckProtectionCleanupStorage(context.Context, string, string) error
		}); ok {
			ctx, cancel := context.WithTimeout(c.taskContext(task), 20*time.Second)
			err := checker.CheckProtectionCleanupStorage(ctx, namespace, task.ProtectionCleanup.StorageRepo)
			cancel()
			if err != nil {
				if !ignoreRemoteError("storage preflight", err) {
					_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_STORAGE_UNAVAILABLE", err.Error())
					return
				}
				skipRemoteCleanup = true
			}
		} else if task.ProtectionCleanup.Force {
			_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_PREFLIGHT_UNAVAILABLE", "storage preflight is required for force cleanup")
			return
		}
	}
	if mode == "drill" || mode == "takeover" {
		waiter, ok := c.applier.(interface {
			VerifyRecoveryNamespaceOwnership(context.Context, kube.RecoveryNamespaceOwnership, string) error
			DeleteOwnedRecoveryNamespace(context.Context, kube.RecoveryNamespaceOwnership, string) error
		})
		if !ok {
			_ = c.sendTaskFailed(task, "DRILL_CLEANUP_UNAVAILABLE", "namespace cleanup is not supported by this agent")
			return
		}
		if len(task.ProtectionCleanup.DrillNamespaces) == 0 {
			_ = c.sendTaskFailed(task, "DRILL_CLEANUP_TARGET_REQUIRED", "at least one drill namespace is required")
			return
		}
		proofs, err := validateRecoveryCleanupCommand(task.ProtectionCleanup, mode, namespace)
		if err != nil {
			_ = c.sendTaskFailed(task, "RECOVERY_CLEANUP_UNSAFE", err.Error())
			return
		}
		for _, proof := range proofs {
			if err := waiter.VerifyRecoveryNamespaceOwnership(c.taskContext(task), proof, mode); err != nil {
				_ = c.sendTaskFailed(task, "RECOVERY_OWNERSHIP_UNVERIFIED", err.Error())
				return
			}
		}
		deletedRestores := []string{}
		for _, restoreName := range uniqueStrings(task.ProtectionCleanup.RestoreNames) {
			if err := deleter.DeleteObject(c.taskContext(task), kube.AppliedObject{
				APIVersion: "velero.io/v1",
				Kind:       "Restore",
				Namespace:  namespace,
				Name:       restoreName,
			}); err != nil {
				_ = c.sendTaskFailedWithDetails(task, "DRILL_RESTORE_DELETE_FAILED", err.Error(), map[string]any{"restoreName": restoreName})
				return
			}
			deletedRestores = append(deletedRestores, restoreName)
		}
		deletedNamespaces := []string{}
		for _, proof := range proofs {
			targetNamespace := proof.Namespace
			targetNamespace = strings.TrimSpace(targetNamespace)
			if targetNamespace == "" || targetNamespace == namespace || slices.Contains(task.ProtectionCleanup.SourceNamespaces, targetNamespace) {
				_ = c.sendTaskFailed(task, "DRILL_CLEANUP_TARGET_UNSAFE", "refusing to delete an empty, agent, or source namespace")
				return
			}
			if err := waiter.DeleteOwnedRecoveryNamespace(c.taskContext(task), proof, mode); err != nil {
				_ = c.sendTaskFailedWithDetails(task, "DRILL_NAMESPACE_DELETE_FAILED", err.Error(), map[string]any{"targetNamespace": targetNamespace})
				return
			}
			deletedNamespaces = append(deletedNamespaces, targetNamespace)
			_ = c.sendTaskProgress(task, map[string]any{"kind": "DrillCleanup", "deletedNamespaces": deletedNamespaces}, 90, "drill namespace deleted")
		}
		if err := c.sendTaskCompleted(task, map[string]any{"kind": "DrillCleanup", "deletedNamespaces": deletedNamespaces, "deletedRestores": deletedRestores}, "drill resources cleaned"); err != nil {
			c.logger.Error("failed to send drill cleanup completed", "task_id", task.TaskID, "error", err)
		}
		return
	}
	deleted := []string{}
	total := len(task.ProtectionCleanup.RestorePoints)
	backupNames := make([]string, 0, total)
	for _, point := range task.ProtectionCleanup.RestorePoints {
		if point.VeleroBackupName != "" {
			backupNames = append(backupNames, point.VeleroBackupName)
		}
		if mode == "target" {
			continue
		}
		pointNamespace := point.Namespace
		if pointNamespace == "" {
			pointNamespace = namespace
		}
		if task.ProtectionCleanup.Force {
			if err := deleter.DeleteObject(c.taskContext(task), kube.AppliedObject{APIVersion: "velero.io/v1", Kind: "Backup", Namespace: pointNamespace, Name: point.VeleroBackupName}); err != nil {
				_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_LOCAL_BACKUP_DELETE_FAILED", err.Error())
				return
			}
			waiter, ok := c.applier.(interface {
				WaitForVeleroBackupRecordDeleted(context.Context, string, string) error
			})
			if !ok {
				_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_LOCAL_VERIFICATION_UNAVAILABLE", "local backup deletion verification is required for force cleanup")
				return
			}
			if err := waiter.WaitForVeleroBackupRecordDeleted(c.taskContext(task), pointNamespace, point.VeleroBackupName); err != nil {
				_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_LOCAL_BACKUP_DELETE_FAILED", err.Error())
				return
			}
			deleted = append(deleted, point.ID)
			continue
		}
		manifest, err := velero.BuildDeleteBackupRequestManifest(pointNamespace, point.VeleroBackupName)
		if err != nil {
			_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_DELETE_MANIFEST_INVALID", err.Error())
			return
		}
		raw, err := kube.ManifestFromStruct(manifest)
		if err != nil {
			_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_DELETE_MANIFEST_INVALID", err.Error())
			return
		}
		if _, err := c.applier.ApplyManifest(c.taskContext(task), raw); err != nil {
			_ = c.sendTaskFailedWithDetails(task, "PROTECTION_CLEANUP_DELETE_SUBMIT_FAILED", err.Error(), map[string]any{
				"restorePointId": point.ID,
				"backupName":     point.VeleroBackupName,
			})
			return
		}
		if c.deleteWaiter != nil {
			if err := c.deleteWaiter.WaitForVeleroBackupDeleted(c.taskContext(task), pointNamespace, point.VeleroBackupName, 10*time.Minute); err != nil {
				_ = c.sendTaskFailedWithDetails(task, "PROTECTION_CLEANUP_BACKUP_DELETE_FAILED", err.Error(), map[string]any{
					"restorePointId": point.ID,
					"backupName":     point.VeleroBackupName,
				})
				return
			}
		}
		deleted = append(deleted, point.ID)
		progress := 100
		if total > 0 {
			progress = 20 + int(float64(len(deleted))/float64(total)*80)
		}
		if err := c.sendTaskProgress(task, map[string]any{
			"kind":      "DeleteBackupRequest",
			"planId":    task.ProtectionCleanup.PlanID,
			"name":      manifest.Metadata.Name,
			"namespace": manifest.Metadata.Namespace,
			"deleted":   deleted,
		}, progress, "protection cleanup deleting restore point data"); err != nil {
			c.logger.Error("failed to send protection cleanup progress", "task_id", task.TaskID, "error", err)
			return
		}
	}
	if mode == "target" {
		if cleaner == nil {
			_ = c.sendTaskFailed(task, "PROTECTION_CLEANUP_CLEANER_UNAVAILABLE", "velero protection cleaner is not configured")
			return
		}
		crDeleted, err := cleaner.DeleteVeleroBackupArtifacts(c.taskContext(task), namespace, backupNames)
		if err != nil {
			_ = c.sendTaskFailedWithDetails(task, "PROTECTION_CLEANUP_TARGET_CR_DELETE_FAILED", err.Error(), map[string]any{
				"backupNames": backupNames,
			})
			return
		}
		prefixCRDeleted, err := cleaner.DeleteVeleroBackupArtifactsByNamePrefix(c.taskContext(task), namespace, task.ProtectionCleanup.BackupNamePrefix)
		if err != nil {
			_ = c.sendTaskFailedWithDetails(task, "PROTECTION_CLEANUP_TARGET_PREFIX_CR_DELETE_FAILED", err.Error(), map[string]any{
				"backupNamePrefix": task.ProtectionCleanup.BackupNamePrefix,
			})
			return
		}
		repoDeleted, err := cleaner.DeleteBackupRepositories(c.taskContext(task), namespace, task.ProtectionCleanup.StorageRepo, task.ProtectionCleanup.SourceNamespaces)
		if err != nil {
			_ = c.sendTaskFailedWithDetails(task, "PROTECTION_CLEANUP_TARGET_REPOSITORY_DELETE_FAILED", err.Error(), map[string]any{
				"storageRepo":      task.ProtectionCleanup.StorageRepo,
				"sourceNamespaces": task.ProtectionCleanup.SourceNamespaces,
			})
			return
		}
		if err := c.sendTaskCompleted(task, map[string]any{
			"kind":                "ProtectionCleanup",
			"mode":                mode,
			"planId":              task.ProtectionCleanup.PlanID,
			"deleted":             deleted,
			"deletedVeleroCRs":    crDeleted,
			"deletedPrefixCRs":    prefixCRDeleted,
			"deletedRepositories": repoDeleted,
		}, "target protection resources cleaned"); err != nil {
			c.logger.Error("failed to send protection cleanup completed", "task_id", task.TaskID, "error", err)
		}
		return
	}
	if task.ProtectionCleanup.ScheduleName != "" {
		if err := deleter.DeleteObject(c.taskContext(task), kube.AppliedObject{
			APIVersion: "velero.io/v1",
			Kind:       "Schedule",
			Namespace:  namespace,
			Name:       task.ProtectionCleanup.ScheduleName,
		}); err != nil {
			_ = c.sendTaskFailedWithDetails(task, "PROTECTION_CLEANUP_SCHEDULE_DELETE_FAILED", err.Error(), map[string]any{
				"scheduleName": task.ProtectionCleanup.ScheduleName,
				"namespace":    namespace,
			})
			return
		}
		if err := c.sendTaskProgress(task, map[string]any{
			"kind":         "ProtectionCleanup",
			"planId":       task.ProtectionCleanup.PlanID,
			"scheduleName": task.ProtectionCleanup.ScheduleName,
			"namespace":    namespace,
			"deleted":      deleted,
		}, 90, "velero schedule deleted"); err != nil {
			c.logger.Error("failed to send protection cleanup progress", "task_id", task.TaskID, "error", err)
			return
		}
	}
	deletedRepositories := []string{}
	deletedKopiaRepositories := []string{}
	deletedPrefixCRs := map[string][]string{}
	deletedBackupObjects := []string{}
	deletedRestoreObjects := []string{}
	if cleaner != nil && task.ProtectionCleanup.StorageRepo != "" {
		var err error
		deletedPrefixCRs, err = cleaner.DeleteVeleroBackupArtifactsByNamePrefix(c.taskContext(task), namespace, task.ProtectionCleanup.BackupNamePrefix)
		if err != nil {
			_ = c.sendTaskFailedWithDetails(task, "PROTECTION_CLEANUP_PREFIX_CR_DELETE_FAILED", err.Error(), map[string]any{
				"backupNamePrefix": task.ProtectionCleanup.BackupNamePrefix,
			})
			return
		}
		deletedRepositories, err = cleaner.DeleteBackupRepositories(c.taskContext(task), namespace, task.ProtectionCleanup.StorageRepo, task.ProtectionCleanup.SourceNamespaces)
		if err != nil {
			_ = c.sendTaskFailedWithDetails(task, "PROTECTION_CLEANUP_REPOSITORY_DELETE_FAILED", err.Error(), map[string]any{
				"storageRepo":      task.ProtectionCleanup.StorageRepo,
				"sourceNamespaces": task.ProtectionCleanup.SourceNamespaces,
			})
			return
		}
		if task.ProtectionCleanup.CleanupObjectStorage && !skipRemoteCleanup {
			remoteContext := c.taskContext(task)
			if task.ProtectionCleanup.Force {
				var cancelRemote context.CancelFunc
				remoteContext, cancelRemote = context.WithTimeout(remoteContext, time.Minute)
				defer cancelRemote()
			}
			remoteContext = kube.WithObjectCleanupProgress(remoteContext, func(prefix string, count int64) {
				_ = c.sendTaskProgress(task, map[string]any{
					"kind": "ProtectionCleanup", "prefix": prefix, "deletedObjects": count,
				}, 90, fmt.Sprintf("Deleted %d objects under %s", count, prefix))
			})
			deletedBackupObjects, err = cleaner.DeleteBackupObjectsByNamePrefix(remoteContext, namespace, task.ProtectionCleanup.StorageRepo, task.ProtectionCleanup.BackupNamePrefix)
			if err != nil && !ignoreRemoteError("backup objects", err) {
				_ = c.sendTaskFailedWithDetails(task, "PROTECTION_CLEANUP_BACKUP_OBJECT_DELETE_FAILED", err.Error(), map[string]any{
					"storageRepo":      task.ProtectionCleanup.StorageRepo,
					"backupNamePrefix": task.ProtectionCleanup.BackupNamePrefix,
					"sourceNamespaces": task.ProtectionCleanup.SourceNamespaces,
				})
				return
			}
			deletedRestoreObjects, err = retryProtectionCleanup(
				remoteContext, c.logger, "restore objects", 3, 500*time.Millisecond,
				func(ctx context.Context) ([]string, error) {
					return cleaner.DeleteRestoreObjects(ctx, namespace, task.ProtectionCleanup.StorageRepo, task.ProtectionCleanup.RestoreNames)
				},
			)
			if err != nil && !ignoreRemoteError("restore objects", err) {
				_ = c.sendTaskFailedWithDetails(task, "PROTECTION_CLEANUP_RESTORE_OBJECT_DELETE_FAILED", err.Error(), map[string]any{
					"storageRepo":  task.ProtectionCleanup.StorageRepo,
					"restoreNames": task.ProtectionCleanup.RestoreNames,
				})
				return
			}
			deletedKopiaRepositories, err = cleaner.DeleteKopiaRepositories(remoteContext, namespace, task.ProtectionCleanup.StorageRepo, task.ProtectionCleanup.SourceNamespaces)
			if err != nil && !ignoreRemoteError("Kopia repository objects", err) {
				_ = c.sendTaskFailedWithDetails(task, "PROTECTION_CLEANUP_KOPIA_DELETE_FAILED", err.Error(), map[string]any{
					"storageRepo":      task.ProtectionCleanup.StorageRepo,
					"sourceNamespaces": task.ProtectionCleanup.SourceNamespaces,
				})
				return
			}
		}
	}
	cleanupMessage := "protection resources cleaned"
	if len(cleanupWarnings) > 0 {
		cleanupMessage = "Force cleanup completed; remote data may remain. " + strings.Join(cleanupWarnings, "; ")
	}
	if err := c.sendTaskCompleted(task, map[string]any{
		"kind":                     "ProtectionCleanup",
		"force":                    task.ProtectionCleanup.Force,
		"warnings":                 cleanupWarnings,
		"remoteDataMayRemain":      len(cleanupWarnings) > 0,
		"mode":                     mode,
		"planId":                   task.ProtectionCleanup.PlanID,
		"scheduleName":             task.ProtectionCleanup.ScheduleName,
		"deleted":                  deleted,
		"deletedPrefixCRs":         deletedPrefixCRs,
		"deletedBackupObjects":     deletedBackupObjects,
		"deletedRestoreObjects":    deletedRestoreObjects,
		"deletedRepositories":      deletedRepositories,
		"deletedKopiaRepositories": deletedKopiaRepositories,
	}, cleanupMessage); err != nil {
		c.logger.Error("failed to send protection cleanup completed", "task_id", task.TaskID, "error", err)
	}
}

func retryProtectionCleanup(
	ctx context.Context,
	logger *slog.Logger,
	operation string,
	retryCount int,
	baseDelay time.Duration,
	fn func(context.Context) ([]string, error),
) ([]string, error) {
	var result []string
	var err error
	for attempt := 0; attempt <= retryCount; attempt++ {
		result, err = fn(ctx)
		if err == nil || !isUncertainKubernetesSubmitError(err) {
			return result, err
		}
		if attempt == retryCount {
			return result, fmt.Errorf("%s failed because the Kubernetes API remained temporarily unavailable after %d retries: %w", operation, retryCount, err)
		}
		delay := baseDelay * time.Duration(attempt+1)
		if logger != nil {
			logger.Warn("temporary Kubernetes API error during protection cleanup; retrying", "operation", operation, "attempt", attempt+1, "retry_in", delay, "error", err)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, ctx.Err()
		case <-timer.C:
		}
	}
	return result, err
}

func retentionCleanupProgress(done int, total int) int {
	if total <= 0 {
		return 100
	}
	progress := int(float64(done) / float64(total) * 100)
	if progress < 1 {
		return 1
	}
	if progress > 99 {
		return 99
	}
	return progress
}

type veleroStatusDecision func(status kube.ManifestStatus, elapsed time.Duration) (terminal bool, success bool, progress int, message string, code string)

func (c *Client) pollVeleroStatus(task protocol.TaskDispatchPayload, object kube.AppliedObject, basePayload map[string]any, decide veleroStatusDecision) {
	interval := veleroPollInterval(object)
	deadline := taskExecutionDeadline(task)
	started := time.Now().UTC()
	// A task deadline is generated by the control plane. If the managed
	// cluster clock is ahead, an otherwise fresh storage task can appear
	// expired before Velero has written the first BSL status. Always allow a
	// short local observation window so the user receives Velero's real S3
	// validation error instead of a misleading STATUS_TIMEOUT.
	if object.Kind == "BackupStorageLocation" && deadline.Before(started.Add(2*time.Minute)) {
		deadline = started.Add(2 * time.Minute)
	}
	progress := 0
	samples := make([]volumeProgressSample, 0, 12)
	var statusReadErrorSince time.Time
	var transfer veleroTransferWatch
	for {
		if c.taskContext(task).Err() != nil {
			return
		}
		readCtx, cancelRead := context.WithTimeout(c.taskContext(task), 20*time.Second)
		status, err := c.statusReader.GetManifestStatus(readCtx, object)
		cancelRead()
		if err != nil {
			now := time.Now().UTC()
			if isTransientKubernetesReadError(err) && (deadline.IsZero() || now.Before(deadline)) {
				if statusReadErrorSince.IsZero() {
					statusReadErrorSince = now
					if task.Type == "backup" {
						_ = c.sendTaskProgress(task, map[string]any{"observationError": err.Error(), "observationState": "retrying"}, progress, "Kubernetes API is temporarily unavailable; retrying backup observation. The backup may still be running.")
					}
				}
				if deadline.IsZero() && now.Sub(statusReadErrorSince) < 2*time.Minute || shouldRetryVeleroStatusRead(err, now, statusReadErrorSince, deadline) {
					if c.logger != nil {
						c.logger.Warn("temporary Kubernetes API error while reading Velero status; retrying", "kind", object.Kind, "name", object.Name, "error", err)
					}
					if !c.waitTaskDelay(task, interval) {
						return
					}
					continue
				}
			}
			_ = c.sendTaskFailed(task, object.Kind+"_STATUS_READ_FAILED", err.Error())
			return
		}
		if !statusReadErrorSince.IsZero() {
			transfer.observedAt = time.Time{}
		}
		statusReadErrorSince = time.Time{}
		terminal, success, nextProgress, message, code := decide(status, time.Since(started))
		if !usesVolumeProgress(object) && nextProgress > progress {
			progress = nextProgress
		}
		if usesVolumeProgress(object) {
			if itemProgress := manifestItemProgress(status); itemProgress > progress {
				progress = itemProgress
			}
		}
		payload := cloneVeleroPayload(basePayload)
		payload["status"] = map[string]any{
			"phase":    status.Phase,
			"message":  status.Message,
			"reason":   status.Reason,
			"errors":   status.Errors,
			"warnings": status.Warnings,
			"raw":      status.Raw,
		}
		if status.ItemsTotal > 0 {
			payload["itemProgress"] = map[string]any{
				"itemsDone":  status.ItemsDone,
				"itemsTotal": status.ItemsTotal,
				"percent":    manifestItemProgressPercent(status),
			}
		}
		volumeReady := !usesVolumeProgress(object)
		volumeCtx, cancelVolume := context.WithTimeout(c.taskContext(task), 20*time.Second)
		volumePayload, volumeProgress, volumeMessage, ready := c.buildVolumeProgressPayload(volumeCtx, object, &samples)
		cancelVolume()
		if volumePayload != nil {
			payload["volumeProgress"] = volumePayload
			if object.Kind == "Backup" && int64FromAny(volumePayload["failedCount"]) > 0 {
				_ = c.sendTaskFailedWithDetails(task, "VOLUME_BACKUP_FAILED", backupVolumeFailureMessage(volumePayload), map[string]any{"velero": payload})
				return
			}
			if failedCount := int64FromAny(volumePayload["failedCount"]); object.Kind == "Restore" && (failedCount > 0 || restorePreparationFailed(volumePayload)) {
				failureCode, failureMessage := restoreVolumeFailureDetails(volumePayload)
				c.failRestoreTask(task, object, failureCode, failureMessage, map[string]any{"velero": payload})
				return
			}
			volumeReady = ready
			if ready && volumeProgress > progress {
				progress = volumeProgress
			}
			if ready && volumeMessage != "" && (status.Phase == "InProgress" || status.Phase == "WaitingForPluginOperations" || status.Phase == "WaitingForPluginOperationsPartiallyFailed") {
				message = volumeMessage
			}
		}
		if terminal {
			if success {
				if object.Kind == "Backup" && task.Backup != nil {
					if preparer, ok := c.applier.(kube.ObjectStoragePreparer); ok {
						ctx, cancel := context.WithTimeout(c.taskContext(task), 30*time.Minute)
						_ = c.sendTaskProgress(task, payload, 99, "Checking repository maintenance")
						if err := preparer.MaintainObjectStorage(ctx, object.Namespace, task.Backup.StorageRepo); err != nil {
							payload["maintenanceWarning"] = "Repository maintenance failed; backup remains available"
							c.logger.Warn("post-backup maintenance failed", "task_id", task.TaskID, "error", err)
						}
						cancel()
					}
				}
				c.attachBackupSizeStats(c.taskContext(task), object, payload)
				if err := c.sendTaskCompleted(task, payload, message); err != nil {
					c.logger.Error("failed to send task completed", "task_id", task.TaskID, "error", err)
				}
				return
			}
			message, payload = c.enrichVeleroFailure(c.taskContext(task), object, payload, status, message)
			if code == "" {
				code = object.Kind + "_FAILED"
			}
			_ = c.sendTaskFailedWithDetails(task, code, message, map[string]any{"velero": payload})
			return
		}
		if object.Kind == "Backup" && transfer.stalled(time.Now(), status, volumePayload, volumeReady, veleroTransferInactivity) {
			_ = c.sendTaskFailedWithDetails(task, "BACKUP_PROGRESS_STALLED", "Velero backup reported no data or item progress for 10 minutes.", map[string]any{"velero": payload})
			return
		}
		if !deadline.IsZero() && time.Now().UTC().After(deadline) {
			_ = c.sendTaskFailedWithDetails(task, object.Kind+"_STATUS_TIMEOUT", "timed out waiting for Velero "+object.Kind+" to complete", map[string]any{"velero": payload})
			return
		}
		if usesVolumeProgress(object) && !volumeReady && status.ItemsTotal <= 0 {
			if !c.waitTaskDelay(task, interval) {
				return
			}
			continue
		}
		if err := c.sendTaskProgress(task, payload, progress, message); err != nil {
			c.logger.Warn("failed to send task progress; continuing observation", "task_id", task.TaskID, "error", err)
		}
		if !c.waitTaskDelay(task, interval) {
			return
		}
	}
}

func (c *Client) pollRestoreStatus(task protocol.TaskDispatchPayload, object kube.AppliedObject, basePayload map[string]any) {
	c.pollVeleroStatusWithSuccess(task, object, basePayload, restoreStatusResult, func(payload map[string]any, message string) {
		if task.Restore != nil && len(task.Restore.ImageMappings) > 0 {
			payload["imageMappingStage"] = "running"
			if err := c.sendTaskProgress(task, payload, 0, "Persistent data restoration completed; applying durable workload image mappings."); err != nil {
				// Progress delivery is advisory. A temporary control-plane or
				// WebSocket outage must not stop the durable restore workflow.
				// The next progress snapshot or the reliable terminal event will
				// reconcile the persisted task after the connection recovers.
				c.logger.Warn("failed to send post-restore image mapping progress; continuing restore", "task_id", task.TaskID, "error", err)
			}
			if c.imageMapper == nil {
				c.failRestoreTask(task, object, "RESTORE_IMAGE_MAPPING_UNAVAILABLE", "workload image mapping is not supported by this agent", map[string]any{"velero": payload})
				return
			}
			updated, err := c.imageMapper.ApplyWorkloadImageMappings(c.taskContext(task), restoreTargetNamespace(task), task.Restore.ImageMappings)
			if err != nil {
				c.failRestoreTask(task, object, "RESTORE_IMAGE_MAPPING_FAILED", err.Error(), map[string]any{"velero": payload})
				return
			}
			payload["imageMappingStage"] = "succeeded"
			payload["imageMapping"] = map[string]any{"updatedContainers": updated, "namespace": restoreTargetNamespace(task)}
		}
		if task.Restore != nil && len(task.Restore.ServiceNodePortMappings) > 0 {
			if c.serviceMapper == nil {
				c.failRestoreTask(task, object, "RESTORE_SERVICE_MAPPING_UNAVAILABLE", "service NodePort mapping is not supported by this agent", nil)
				return
			}
			groups, err := restoreServiceNodePortMappings(task)
			if err != nil {
				c.failRestoreTask(task, object, "RESTORE_SERVICE_MAPPING_FAILED", err.Error(), map[string]any{"velero": payload})
				return
			}
			updated := 0
			for namespace, mappings := range groups {
				changed, err := c.serviceMapper.ApplyServiceNodePortMappings(c.taskContext(task), namespace, mappings)
				if err != nil {
					c.failRestoreTask(task, object, "RESTORE_SERVICE_MAPPING_FAILED", err.Error(), map[string]any{"velero": payload})
					return
				}
				updated += changed
			}
			payload["serviceNodePortMapping"] = map[string]any{"updatedServices": updated, "namespace": restoreTargetNamespace(task)}
		}
		if c.readiness == nil || task.Restore == nil || !task.Restore.WaitForWorkloads {
			payload["readinessStage"] = "skipped"
			payload["applicationValidationStage"] = "skipped"
			if err := c.sendTaskCompleted(task, payload, message); err != nil {
				c.logger.Error("failed to send task completed", "task_id", task.TaskID, "error", err)
			}
			return
		}
		c.pollRestoredNamespaceReady(task, object, payload, restoreTargetNamespace(task), message)
	})
}

func (c *Client) pollVeleroStatusWithSuccess(task protocol.TaskDispatchPayload, object kube.AppliedObject, basePayload map[string]any, decide veleroStatusDecision, onSuccess func(map[string]any, string)) {
	const restoreReconcileConflictGrace = 10 * time.Minute
	interval := veleroPollInterval(object)
	deadline := taskExecutionDeadline(task)
	started := time.Now().UTC()
	progress := 0
	samples := make([]volumeProgressSample, 0, 12)
	var statusReadErrorSince time.Time
	var restoreReconcileConflictSince time.Time
	var transfer veleroTransferWatch
	for {
		if c.taskContext(task).Err() != nil {
			return
		}
		readContext, cancelRead := context.WithTimeout(c.taskContext(task), 20*time.Second)
		status, err := c.statusReader.GetManifestStatus(readContext, object)
		cancelRead()
		if err != nil {
			now := time.Now().UTC()
			if isTransientKubernetesReadError(err) && (deadline.IsZero() || now.Before(deadline)) {
				if statusReadErrorSince.IsZero() {
					statusReadErrorSince = now
				}
				if (deadline.IsZero() && now.Sub(statusReadErrorSince) < 2*time.Minute) || shouldRetryVeleroStatusRead(err, now, statusReadErrorSince, deadline) {
					if c.logger != nil {
						c.logger.Warn("temporary Kubernetes API error while reading Velero status; retrying", "kind", object.Kind, "name", object.Name, "error", err)
					}
					if !c.waitTaskDelay(task, interval) {
						return
					}
					continue
				}
			}
			c.failRestoreTask(task, object, object.Kind+"_STATUS_READ_FAILED", err.Error(), nil)
			return
		}
		if !statusReadErrorSince.IsZero() {
			transfer.observedAt = time.Time{}
		}
		statusReadErrorSince = time.Time{}
		terminal, success, nextProgress, message, code := decide(status, time.Since(started))
		if object.Kind == "Restore" && isTransientRestoreReconcileConflict(status) {
			if restoreReconcileConflictSince.IsZero() {
				restoreReconcileConflictSince = time.Now().UTC()
			}
			if time.Since(restoreReconcileConflictSince) < restoreReconcileConflictGrace && (deadline.IsZero() || time.Now().UTC().Before(deadline)) {
				// Velero can publish this Failed phase when an API outage causes a
				// second reconciliation while the original restore worker is still
				// active. Treating it as terminal would cancel that valid worker and
				// delete its destination. Keep observing until the original worker
				// converges or the bounded grace period expires.
				terminal = false
				success = false
				code = ""
				message = "Velero restore reconciliation is resuming after a Kubernetes API interruption."
				if c.logger != nil {
					c.logger.Warn("Velero restore reports another reconciliation still active; continuing to observe",
						"task_id", task.TaskID, "restore", object.Name, "phase", status.Phase,
						"grace_elapsed", time.Since(restoreReconcileConflictSince))
				}
			}
		} else {
			restoreReconcileConflictSince = time.Time{}
		}
		if !usesVolumeProgress(object) && nextProgress > progress {
			progress = nextProgress
		}
		payload := cloneVeleroPayload(basePayload)
		payload["status"] = map[string]any{
			"phase":    status.Phase,
			"message":  status.Message,
			"reason":   status.Reason,
			"errors":   status.Errors,
			"warnings": status.Warnings,
			"raw":      status.Raw,
		}
		volumeReady := !usesVolumeProgress(object)
		volumeContext, cancelVolume := context.WithTimeout(c.taskContext(task), 20*time.Second)
		volumePayload, volumeProgress, volumeMessage, ready := c.buildVolumeProgressPayload(volumeContext, object, &samples)
		cancelVolume()
		if volumePayload != nil {
			payload["volumeProgress"] = volumePayload
			if failedCount := int64FromAny(volumePayload["failedCount"]); object.Kind == "Restore" && (failedCount > 0 || restorePreparationFailed(volumePayload)) {
				failureCode, failureMessage := restoreVolumeFailureDetails(volumePayload)
				c.failRestoreTask(task, object, failureCode, failureMessage, map[string]any{"velero": payload})
				return
			}
			volumeReady = ready
			if ready && volumeProgress > progress {
				progress = volumeProgress
			}
			if ready && volumeMessage != "" && status.Phase == "InProgress" {
				message = volumeMessage
			}
		}
		if terminal {
			if success {
				c.attachBackupSizeStats(c.taskContext(task), object, payload)
				onSuccess(payload, message)
				return
			}
			message, payload = c.enrichVeleroFailure(c.taskContext(task), object, payload, status, message)
			if object.Kind == "Restore" && isTargetClusterAPIUnavailable(status, message) {
				code = "TARGET_CLUSTER_API_UNAVAILABLE"
				message = "Target cluster Kubernetes API was unavailable during restoration. Verify target cluster control-plane health and review the last reported volume progress before retrying."
				payload["failureClassification"] = map[string]any{
					"kind":      "target_cluster_api_unavailable",
					"retryable": true,
				}
			}
			if code == "" {
				code = object.Kind + "_FAILED"
			}
			c.failRestoreTask(task, object, code, message, map[string]any{"velero": payload})
			return
		}
		if object.Kind == "Restore" && transfer.stalled(time.Now(), status, volumePayload, volumeReady, veleroTransferInactivity) {
			if failure, ok := c.restoreDataPathFailure(task, object, started); ok {
				payload["dataPathFailure"] = map[string]any{
					"pod": failure.Pod, "node": failure.Node, "logDetail": failure.LogDetail,
				}
				c.failRestoreTask(task, object, failure.Code, failure.Message, map[string]any{"velero": payload})
				return
			}
			message := fmt.Sprintf("persistent volume restoration made no progress for %s while Restore %s/%s remained %s. Check target storage provisioning, attachment, and node-agent health before retrying", veleroTransferInactivity, object.Namespace, object.Name, status.Phase)
			c.failRestoreTask(task, object, "RESTORE_VOLUME_PROGRESS_STALLED", message, map[string]any{"velero": payload})
			return
		}
		if !deadline.IsZero() && time.Now().UTC().After(deadline) {
			c.failRestoreTask(task, object, object.Kind+"_STATUS_TIMEOUT", "timed out waiting for Velero "+object.Kind+" to complete", nil)
			return
		}
		if err := c.sendTaskProgress(task, payload, progress, message); err != nil {
			c.logger.Warn("failed to send task progress; continuing observation", "task_id", task.TaskID, "error", err)
		}
		if !c.waitTaskDelay(task, interval) {
			return
		}
	}
}

// isTargetClusterAPIUnavailable identifies transport failures reported by
// Velero when it cannot reach the target Kubernetes API. These are transient
// control-plane failures and should be presented separately from restore-data
// or manifest errors.
func isTargetClusterAPIUnavailable(status kube.ManifestStatus, message string) bool {
	text := strings.ToLower(strings.Join([]string{status.Message, status.Reason, message, fmt.Sprint(status.Raw)}, " "))
	for _, needle := range []string{
		"connection refused", "unexpected eof", "connection reset", "no route to host",
		"network is unreachable", "i/o timeout", "context deadline exceeded",
		"the api server may have been down", "apiserver may have been down",
	} {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

// failRestoreTask preserves the ordering required for a safe Drill failure:
// stop Velero's asynchronous volume work first, remove only the isolated Drill
// namespace, and publish the terminal platform event last. This prevents a
// failed task from leaving a DataDownload writing into a namespace that a
// subsequent Drill may reuse.
func (c *Client) failRestoreTask(task protocol.TaskDispatchPayload, object kube.AppliedObject, code, message string, details map[string]any) {
	if c.ledger.abortRequested(task.TaskID) {
		return
	}
	if details == nil {
		details = map[string]any{}
	} else {
		details = cloneVeleroPayload(details)
	}
	cleanup := map[string]any{"cancelRequested": false, "cancelConfirmed": false, "restoreDeleted": false, "namespaceDeleted": false}
	if canceler, ok := c.applier.(kube.RestoreVolumeCanceler); ok && canceler != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := canceler.CancelRestoreVolumeOperations(ctx, object.Namespace, object.Name)
		cancel()
		cleanup["cancelRequested"] = true
		if err != nil {
			cleanup["cancelWarning"] = err.Error()
		} else {
			cleanup["cancelConfirmed"] = true
		}
	} else {
		cleanup["cancelWarning"] = "restore volume cancellation is not supported by this agent"
	}
	// Only remove Restore-owned objects after node-agent writes have stopped.
	// OADP 1.3 PodVolumeRestore has no cancellation field, so a timeout here
	// means cleanup must be deferred rather than deleting a live destination.
	if cleanup["cancelConfirmed"] == true {
		if !c.deleteFailedDrillResources(task, object, cleanup) {
			cleanup["deferredCleanup"] = true
			if err := c.ledger.markCleanupPending(task.TaskID, true); err != nil {
				cleanup["cleanupLedgerWarning"] = err.Error()
			}
			go c.finishFailedDrillCleanup(task, object)
		}
	} else {
		cleanup["deferredCleanup"] = true
		if err := c.ledger.markCleanupPending(task.TaskID, true); err != nil {
			cleanup["cleanupLedgerWarning"] = err.Error()
		}
		go c.finishFailedDrillCleanup(task, object)
	}

	target := strings.TrimSpace(restoreTargetNamespace(task))
	if cleanup["cancelConfirmed"] == true && cleanup["restoreDeleted"] == true && task.Type == "drill" && target != "" && target != c.cfg.Namespace {
		{
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			err := c.deleteFailedOwnedDrillNamespaces(ctx, task)
			cancel()
			if err != nil {
				cleanup["cleanupWarning"] = err.Error()
				cleanup["deferredCleanup"] = true
				if ledgerErr := c.ledger.markCleanupPending(task.TaskID, true); ledgerErr != nil {
					cleanup["cleanupLedgerWarning"] = ledgerErr.Error()
				}
				go c.finishFailedDrillCleanup(task, object)
			} else {
				cleanup["namespaceDeleted"] = true
			}
		}
	}
	details["restoreCleanup"] = cleanup
	_ = c.sendTaskFailedWithDetails(task, code, message, details)
}

func (c *Client) deleteFailedDrillResources(task protocol.TaskDispatchPayload, object kube.AppliedObject, cleanup map[string]any) bool {
	if deleter, ok := c.applier.(kube.ObjectDeleter); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := deleter.DeleteObject(ctx, object)
		cancel()
		if err != nil {
			cleanup["restoreDeleteWarning"] = err.Error()
			return false
		} else {
			cleanup["restoreDeleted"] = true
		}
		return true
	}
	cleanup["restoreDeleteWarning"] = "restore deletion is not supported by this agent"
	return false
}

func (c *Client) finishFailedDrillCleanup(task protocol.TaskDispatchPayload, object kube.AppliedObject) {
	canceler, ok := c.applier.(kube.RestoreVolumeCanceler)
	if !ok || canceler == nil {
		return
	}
	err := canceler.CancelRestoreVolumeOperations(context.Background(), object.Namespace, object.Name)
	if err != nil {
		c.logger.Warn("deferred Drill cleanup could not confirm volume operations stopped", "task_id", task.TaskID, "restore", object.Name, "error", err)
		return
	}
	cleanup := map[string]any{"cancelConfirmed": true}
	if !c.deleteFailedDrillResources(task, object, cleanup) {
		c.logger.Warn("deferred Drill cleanup could not delete Restore; keeping cleanup pending", "task_id", task.TaskID, "restore", object.Name, "warning", cleanup["restoreDeleteWarning"])
		return
	}
	target := strings.TrimSpace(restoreTargetNamespace(task))
	if task.Type == "drill" && target != "" && target != c.cfg.Namespace {
		{
			err := c.deleteFailedOwnedDrillNamespaces(context.Background(), task)
			if err != nil {
				c.logger.Warn("deferred Drill namespace cleanup failed", "task_id", task.TaskID, "namespace", target, "error", err)
				return
			}
		}
	}
	c.logger.Info("deferred Drill cleanup completed after volume operations stopped", "task_id", task.TaskID, "restore", object.Name, "namespace", target)
	if err := c.ledger.markCleanupPending(task.TaskID, false); err != nil {
		c.logger.Warn("failed to clear persisted Drill cleanup marker", "task_id", task.TaskID, "error", err)
	}
}

func (c *Client) restoreDataPathFailure(task protocol.TaskDispatchPayload, object kube.AppliedObject, since time.Time) (kube.RestoreDataPathFailure, bool) {
	reader, ok := c.agentRuntime.(kube.RestoreDataPathFailureReader)
	if !ok || reader == nil {
		return kube.RestoreDataPathFailure{}, false
	}
	ctx, cancel := context.WithTimeout(c.taskContext(task), 10*time.Second)
	defer cancel()
	failure, found, err := reader.FindRestoreDataPathFailure(ctx, object.Namespace, object.Name, since)
	if err != nil {
		if c.logger != nil {
			c.logger.Warn("failed to inspect restore data path logs", "task_id", task.TaskID, "restore", object.Name, "error", err)
		}
		return kube.RestoreDataPathFailure{}, false
	}
	return failure, found
}

func (c *Client) pollRestoredNamespaceReady(task protocol.TaskDispatchPayload, object kube.AppliedObject, basePayload map[string]any, namespace string, restoreMessage string) {
	deadline := taskExecutionDeadline(task)
	ctx := c.taskContext(task)
	c.taskRunMu.Lock()
	if run := c.taskRuns[task.TaskID]; run != nil {
		run.readinessOwnsDeadline = true
	}
	c.taskRunMu.Unlock()
	startPayload := cloneVeleroPayload(basePayload)
	startPayload["readinessStage"] = "started"
	startedAt := time.Now().UTC()
	startPayload["readinessStartedAt"] = startedAt
	lastReadiness := ""
	lastReportedAt := time.Time{}
	var lastObserved *kube.NamespaceReadiness
	var lastObservedAt time.Time
	previousObjects := map[string]kube.ReadinessObject{}
	missingPVCObservedAt := time.Time{}
	var schedulingBlockers map[string]time.Time
	var readErrorSince time.Time
	lastPayload := startPayload
	finished := false
	fail := func(code, message string, payload map[string]any) {
		finished = true
		c.failRestoreTask(task, object, code, message, map[string]any{"velero": payload})
	}
	defer func() {
		if !finished && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			message := "Timed out waiting for restored workloads."
			if lastObserved != nil {
				message += " " + restoreReadinessProgressMessage(*lastObserved)
			}
			fail("RESTORE_READINESS_TIMEOUT", message, lastPayload)
		}
	}()
	if err := c.sendTaskProgress(task, startPayload, 0, "Resource and volume data restoration completed; restored application readiness validation started."); err != nil {
		c.logger.Warn("failed to send restore readiness start event; continuing readiness checks", "task_id", task.TaskID, "error", err)
	}
	for {
		if c.taskContext(task).Err() != nil {
			return
		}
		c.taskRunMu.Lock()
		skipReadiness := false
		if run := c.taskRuns[task.TaskID]; run != nil {
			skipReadiness = run.skipWorkloadReady.Load()
		}
		c.taskRunMu.Unlock()
		if skipReadiness {
			payload := cloneVeleroPayload(lastPayload)
			payload["readinessStage"] = "skipped"
			payload["applicationValidationStage"] = "skipped"
			payload["skipWaitForWorkloadReady"] = true
			_ = c.sendTaskProgress(task, payload, 0, "Workload readiness wait skipped by user.")
			_ = c.sendTaskCompleted(task, payload, restoreMessage+"; workload readiness wait skipped")
			return
		}
		readContext, cancelRead := context.WithTimeout(c.taskContext(task), 20*time.Second)
		readiness, err := c.restoredNamespacesReadiness(readContext, task)
		cancelRead()
		payload := cloneVeleroPayload(basePayload)
		payload["readinessStartedAt"] = startedAt
		if !deadline.IsZero() {
			payload["readinessDeadline"] = deadline
		}
		// Keep the phase monotonic on every readiness poll. Without this marker,
		// subsequent samples rebuild recoveryStages from the pre-readiness base
		// payload and regress Waiting for Workloads from running to pending.
		payload["readinessStage"] = "started"
		lastPayload = payload
		if err == nil {
			readErrorSince = time.Time{}
			for index := range readiness.Objects {
				object := &readiness.Objects[index]
				key := object.Namespace + "/" + object.Kind + "/" + object.Name + "/" + object.UID
				previous, exists := previousObjects[key]
				object.Since = time.Now().UTC()
				if exists && previous.State == object.State && previous.Reason == object.Reason && previous.Container == object.Container {
					object.Since = previous.Since
				}
				previousObjects[key] = *object
			}
			lastObserved = &readiness
			lastObservedAt = time.Now().UTC()
			payload["readinessObservedAt"] = lastObservedAt
			payload["readiness"] = readiness
			if readiness.FailureCode != "" {
				if readiness.FailureCode == "RESTORE_EXPECTED_PVC_MISSING" && missingPVCObservedAt.IsZero() {
					missingPVCObservedAt = time.Now()
				}
				if readiness.FailureCode != "RESTORE_EXPECTED_PVC_MISSING" || time.Since(missingPVCObservedAt) >= 15*time.Second {
					fail(readiness.FailureCode, readiness.FailureMessage, payload)
					return
				}
			} else {
				missingPVCObservedAt = time.Time{}
			}
			if readiness.Ready {
				finished = true
				payload["readinessStage"] = "succeeded"
				if task.Restore != nil && task.Restore.RunValidation {
					payload["applicationValidationStage"] = "succeeded"
					payload["applicationValidation"] = map[string]any{"type": "kubernetes-readiness", "namespace": namespace, "result": "passed", "message": "Namespace, workloads, and pods are ready."}
				} else {
					payload["applicationValidationStage"] = "skipped"
				}
				if err := c.sendTaskProgress(task, payload, 0, "Restored application readiness validation completed successfully."); err != nil {
					c.logger.Warn("failed to send restore readiness success event; sending reliable completion", "task_id", task.TaskID, "error", err)
				}
				if err := c.sendTaskCompleted(task, payload, restoreMessage+"; restored application is ready"); err != nil {
					c.logger.Error("failed to send task completed", "task_id", task.TaskID, "error", err)
				}
				return
			}
			if task.Type == "drill" {
				var blocker string
				schedulingBlockers, blocker = observeDrillSchedulingBlockers(readiness.Objects, schedulingBlockers, time.Now())
				if blocker != "" {
					fail("RESTORE_WORKLOAD_UNSCHEDULABLE", blocker, payload)
					return
				}
			}
			snapshot := readinessSnapshotKey(readiness)
			changed := snapshot != lastReadiness
			payload["readinessChanged"] = changed
			if changed || time.Since(lastReportedAt) >= 30*time.Second {
				if err := c.sendTaskProgress(task, payload, 0, restoreReadinessProgressMessage(readiness)); err != nil {
					c.logger.Warn("failed to send restore readiness progress; continuing readiness checks", "task_id", task.TaskID, "error", err)
				} else {
					lastReadiness, lastReportedAt = snapshot, time.Now()
				}
			}
		} else {
			payload["readinessObservationError"] = "Unable to read Kubernetes readiness; retrying."
			if apierrors.IsNotFound(err) {
				payload["readinessObservationError"] = "A readiness resource was not found; retrying Kubernetes checks."
			}
			if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
				payload["readinessObservationError"] = "Kubernetes readiness access was denied; check agent permissions."
			}
			if lastObserved != nil {
				payload["readiness"] = lastObserved
				payload["readinessObservedAt"] = lastObservedAt
			}
			schedulingBlockers = nil
			if ctx.Err() != nil {
				return
			}
			if readErrorSince.IsZero() {
				readErrorSince = time.Now()
			}
			if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) || time.Since(readErrorSince) >= 2*time.Minute {
				fail("RESTORE_READINESS_READ_FAILED", err.Error(), payload)
				return
			}
			observationKey := fmt.Sprint(payload["readinessObservationError"])
			payload["readinessChanged"] = lastReadiness != observationKey
			if lastReadiness != observationKey || time.Since(lastReportedAt) >= 30*time.Second {
				if err := c.sendTaskProgress(task, payload, 0, observationKey); err != nil {
					c.logger.Warn("failed to send restore readiness progress; continuing readiness checks", "task_id", task.TaskID, "error", err)
				} else {
					lastReadiness, lastReportedAt = observationKey, time.Now()
				}
			}
		}
		if !c.waitTaskDelay(task, 5*time.Second) {
			return
		}
	}
}

func readinessSnapshotKey(readiness kube.NamespaceReadiness) string {
	readiness.ImageEvents = append([]kube.ReadinessImageEvent(nil), readiness.ImageEvents...)
	for index := range readiness.ImageEvents {
		readiness.ImageEvents[index].LastAt = time.Time{}
		readiness.ImageEvents[index].Count = 0
	}
	readiness.Objects = append([]kube.ReadinessObject(nil), readiness.Objects...)
	for index := range readiness.Objects {
		readiness.Objects[index].EventAt = time.Time{}
		readiness.Objects[index].EventCount = 0
	}
	encoded, _ := json.Marshal(readiness)
	return string(encoded)
}

func restoreReadinessProgressMessage(readiness kube.NamespaceReadiness) string {
	message := fmt.Sprintf(
		"Restored application readiness validation is in progress: namespace %s is %s; pods %d/%d ready; workloads %d/%d ready",
		readiness.Namespace,
		strings.ToLower(readiness.NamespacePhase),
		readiness.ReadyPodCount,
		readiness.PodCount,
		readiness.ReadyWorkloads,
		readiness.WorkloadCount,
	)
	if strings.TrimSpace(readiness.Message) != "" {
		message += "; " + strings.TrimSuffix(strings.TrimSpace(readiness.Message), ".")
	}
	for _, object := range readiness.Objects {
		if object.Kind == "Pod" && object.State != "Ready" {
			message += "; " + object.Name + ": " + object.State
			if object.Reason != "" {
				message += " (" + object.Reason + ")"
			}
		}
	}
	return message + "."
}

func (c *Client) enrichVeleroFailure(ctx context.Context, object kube.AppliedObject, payload map[string]any, status kube.ManifestStatus, fallback string) (string, map[string]any) {
	message := fallback
	if status.Message != "" {
		message = status.Message
	}
	if object.Kind == "Backup" {
		return c.enrichBackupFailure(ctx, object, payload, status, message)
	}
	if object.Kind != "Restore" {
		return message, payload
	}
	// FailedValidation happens before Velero writes a restore-results object.
	// Preserve its authoritative validationErrors instead of replacing it with
	// the inevitable secondary object-storage "key does not exist" error.
	if strings.EqualFold(status.Phase, "FailedValidation") {
		if strings.TrimSpace(message) == "" {
			message = "Velero rejected the restore during validation."
		}
		return message, payload
	}
	summary := c.restoreResultSummary(ctx, object, payload)
	if summary.Key != "" || len(summary.Errors) > 0 || len(summary.Warnings) > 0 {
		payload["restoreResults"] = map[string]any{
			"key":          summary.Key,
			"errorCount":   summary.ErrorCount,
			"warningCount": summary.WarningCount,
			"errors":       summary.Errors,
			"warnings":     summary.Warnings,
		}
	}
	if len(summary.Errors) > 0 && !restoreResultReadFailed(summary) {
		return summarizeRestoreFailure(summary.Errors[0], summary.ErrorCount), payload
	}
	if status.Errors > 0 {
		return fmt.Sprintf("velero restore failed with %d error(s); restore result details are not available yet", status.Errors), payload
	}
	return message, payload
}

func isTransientRestoreReconcileConflict(status kube.ManifestStatus) bool {
	if !strings.EqualFold(strings.TrimSpace(status.Phase), "Failed") {
		return false
	}
	text := strings.ToLower(strings.Join([]string{status.Message, status.Reason}, " "))
	return strings.Contains(text, "restore from previous reconcile still in progress") ||
		strings.Contains(text, "previous reconcile still in progress")
}

func restoreResultReadFailed(summary kube.RestoreResultSummary) bool {
	if len(summary.Errors) != 1 {
		return false
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(summary.Errors[0])), "failed to read velero restore results:")
}

func (c *Client) restoreResultSummary(ctx context.Context, object kube.AppliedObject, payload map[string]any) kube.RestoreResultSummary {
	if c.statsReader == nil {
		return kube.RestoreResultSummary{}
	}
	storageLocation := backupStorageLocationFromPayload(payload)
	if storageLocation == "" {
		return kube.RestoreResultSummary{}
	}
	summary, err := c.statsReader.GetRestoreResultSummary(ctx, object.Namespace, storageLocation, object.Name)
	if err != nil {
		return kube.RestoreResultSummary{
			Key:    restoreResultsObjectKey(object.Name),
			Errors: []string{"failed to read Velero restore results: " + err.Error()},
		}
	}
	return summary
}

func summarizeRestoreFailure(firstError string, total int) string {
	firstError = strings.TrimSpace(firstError)
	if firstError == "" {
		return "velero restore failed"
	}
	if total > 1 {
		return fmt.Sprintf("%s; %d restore errors total", firstError, total)
	}
	return firstError
}

func restoreResultsObjectKey(restoreName string) string {
	parts := []string{"restores", restoreName, "restore-" + restoreName + "-results.gz"}
	return strings.Join(parts, "/")
}

func restoreTargetNamespace(task protocol.TaskDispatchPayload) string {
	if task.Restore == nil {
		return ""
	}
	if task.Restore.TargetNamespace != "" {
		return task.Restore.TargetNamespace
	}
	return task.Restore.SourceNamespace
}

func (c *Client) requireBackupStorageLocation(ctx context.Context, name string) error {
	return c.requireBackupStorageLocationWithRetry(ctx, name, backupStorageLocationRetryCount, backupStorageLocationRetryDelay)
}

func (c *Client) requireBackupStorageLocationWithRetry(ctx context.Context, name string, retryCount int, baseDelay time.Duration) error {
	if name == "" {
		return errors.New("backup storage location is required before starting this task")
	}
	if c.statusReader == nil {
		return nil
	}
	object := kube.AppliedObject{
		APIVersion: "velero.io/v1",
		Kind:       "BackupStorageLocation",
		Namespace:  c.cfg.Namespace,
		Name:       name,
	}
	var status kube.ManifestStatus
	var err error
	for attempt := 0; attempt <= retryCount; attempt++ {
		checkCtx, cancel := context.WithTimeout(ctx, backupStorageLocationCheckTimeout)
		status, err = c.statusReader.GetManifestStatus(checkCtx, object)
		cancel()
		if err == nil {
			break
		}
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("BackupStorageLocation %s is not configured in namespace %s", name, c.cfg.Namespace)
		}
		if !isTransientKubernetesReadError(err) {
			return fmt.Errorf("BackupStorageLocation %s could not be read from namespace %s: %w", name, c.cfg.Namespace, err)
		}
		if attempt == retryCount {
			return fmt.Errorf("BackupStorageLocation %s could not be verified because the Kubernetes API is temporarily unavailable after %d retries: %w", name, retryCount, err)
		}
		if c.logger != nil {
			c.logger.Warn("temporary Kubernetes API error while checking backup storage location; retrying",
				"storage_location", name,
				"attempt", attempt+1,
				"retry_in", baseDelay*time.Duration(attempt+1),
				"error", err,
			)
		}
		if baseDelay > 0 {
			timer := time.NewTimer(baseDelay * time.Duration(attempt+1))
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	if status.Phase != "Available" {
		if status.Message != "" {
			return errors.New("BackupStorageLocation " + name + " is " + status.Phase + ": " + status.Message)
		}
		if status.Phase == "" {
			return errors.New("BackupStorageLocation " + name + " has no Available status yet")
		}
		return errors.New("BackupStorageLocation " + name + " is " + status.Phase)
	}
	return nil
}

func isTransientKubernetesReadError(err error) bool {
	return err != nil && (apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err) || apierrors.IsTooManyRequests(err) || isUncertainKubernetesSubmitError(err))
}

func shouldRetryVeleroStatusRead(err error, now time.Time, firstErrorAt time.Time, taskDeadline time.Time) bool {
	// A transient Kubernetes API outage does not tell us whether Velero's
	// operation failed. Keep observing until the task deadline so a completed
	// backup/restore can still converge after the API recovers. Failing after a
	// short, independent grace period can discard a perfectly valid operation.
	return isTransientKubernetesReadError(err) && now.Before(taskDeadline) && !firstErrorAt.IsZero()
}

func (c *Client) waitForBackupStorageLocation(ctx context.Context, name string, timeout time.Duration) error {
	if timeout <= 0 || c.statusReader == nil {
		return c.requireBackupStorageLocation(ctx, name)
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		lastErr = c.requireBackupStorageLocation(ctx, name)
		if lastErr == nil {
			return nil
		}
		// A successful API read that proves the BSL is missing or unavailable is
		// authoritative and should fail immediately. Only transport/API outages
		// benefit from waiting; retrying configuration errors merely hides them.
		if !isTransientKubernetesReadError(lastErr) {
			return lastErr
		}
		if time.Now().After(deadline) {
			return lastErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

func storagePreflightWait(taskDeadline time.Time) time.Duration {
	const maximum = 10 * time.Minute
	if taskDeadline.IsZero() {
		return maximum
	}
	remaining := time.Until(taskDeadline)
	if remaining <= 0 {
		return 0
	}
	if remaining < maximum {
		return remaining
	}
	return maximum
}

func backupStatusResult(status kube.ManifestStatus, elapsed time.Duration) (bool, bool, int, string, string) {
	switch status.Phase {
	case "Completed":
		return true, true, 100, "Backup completed successfully.", ""
	case "FailedValidation", "Failed", "PartiallyFailed":
		return true, false, 100, "velero backup failed", "BACKUP_FAILED"
	case "InProgress":
		return false, false, 70, "Application resource backup is in progress.", ""
	case "WaitingForPluginOperations", "WaitingForPluginOperationsPartiallyFailed":
		return false, false, 70, "Waiting for volume preparation and data transfer to complete.", ""
	case "Finalizing", "FinalizingPartiallyFailed":
		return false, false, 90, "Backup finalization is in progress.", ""
	case "New":
		return false, false, 30, "Backup operation queued.", ""
	default:
		return false, false, progressFromElapsed(elapsed), "Waiting for the backup operation to start.", ""
	}
}

func restoreStatusResult(status kube.ManifestStatus, _ time.Duration) (bool, bool, int, string, string) {
	switch status.Phase {
	case "Completed":
		return true, true, 0, "Resource restoration completed successfully.", ""
	case "FailedValidation", "Failed", "PartiallyFailed":
		return true, false, 0, "velero restore failed", "RESTORE_FAILED"
	case "InProgress":
		return false, false, 0, "Application resource restoration is in progress.", ""
	case "WaitingForPluginOperations", "WaitingForPluginOperationsPartiallyFailed":
		return false, false, 0, "Waiting for volume preparation and data restoration to complete.", ""
	case "Finalizing", "FinalizingPartiallyFailed":
		return false, false, 0, "Resource restoration finalization is in progress.", ""
	case "New":
		return false, false, 0, "Restore operation queued.", ""
	default:
		return false, false, 0, "Waiting for the restore operation to start.", ""
	}
}

func storageStatusResult(status kube.ManifestStatus, elapsed time.Duration) (bool, bool, int, string, string) {
	switch status.Phase {
	case "Available":
		return true, true, 100, "backup storage location available", ""
	case "Unavailable":
		return true, false, 100, "backup storage location unavailable", "BSL_UNAVAILABLE"
	default:
		return false, false, progressFromElapsed(elapsed), "waiting for backup storage location validation", ""
	}
}

func usesVolumeProgress(object kube.AppliedObject) bool {
	return object.Kind == "Backup" || object.Kind == "Restore"
}

func veleroPollInterval(object kube.AppliedObject) time.Duration {
	if usesVolumeProgress(object) {
		return 2 * time.Second
	}
	return 5 * time.Second
}

func (c *Client) buildVolumeProgressPayload(ctx context.Context, object kube.AppliedObject, samples *[]volumeProgressSample) (map[string]any, int, string, bool) {
	if c.volumeReader == nil {
		return nil, 0, "", false
	}
	var progress kube.VolumeProgress
	var err error
	operation := ""
	switch object.Kind {
	case "Backup":
		operation = "backup"
		progress, err = c.volumeReader.GetBackupVolumeProgress(ctx, object.Namespace, object.Name)
	case "Restore":
		operation = "restore"
		progress, err = c.volumeReader.GetRestoreVolumeProgress(ctx, object.Namespace, object.Name)
	default:
		return nil, 0, "", false
	}
	if err != nil {
		return nil, 0, "", false
	}
	if len(progress.Items) == 0 {
		if object.Kind == "Backup" && progress.DiscoveryComplete && progress.DiscoveryCount == 0 {
			return map[string]any{"discoveryComplete": true, "discoveryCount": 0, "itemCount": 0}, 0, "", false
		}
		return nil, 0, "", false
	}

	evidence := preserveRestoreVolumeEvidence(&progress, *samples)
	now := time.Now().UTC()
	*samples = append(*samples, volumeProgressSample{bytesDone: progress.BytesDone, observed: now, volumeEvidence: evidence})
	cutoff := now.Add(-60 * time.Second)
	kept := (*samples)[:0]
	for _, sample := range *samples {
		if sample.observed.After(cutoff) || len(*samples) <= 2 {
			kept = append(kept, sample)
		}
	}
	*samples = kept

	speedBytesPerSecond := estimateBytesPerSecond(*samples)
	etaSeconds := int64(0)
	if progress.KnownTotal && progress.TotalBytes > progress.BytesDone && speedBytesPerSecond > 0 {
		etaSeconds = int64(float64(progress.TotalBytes-progress.BytesDone) / speedBytesPerSecond)
	}
	percent := 0
	if progress.AllTotalsKnown && progress.TotalBytes > 0 {
		percent = int((progress.BytesDone * 100) / progress.TotalBytes)
		if percent > 99 && progress.BytesDone < progress.TotalBytes {
			percent = 99
		}
	}
	taskProgress := percent
	if taskProgress > 99 && progress.BytesDone < progress.TotalBytes {
		taskProgress = 99
	}

	items := make([]map[string]any, 0, len(progress.Items))
	for _, item := range progress.Items {
		items = append(items, map[string]any{
			"snapshotReady":        item.SnapshotReady,
			"snapshotClass":        item.SnapshotClass,
			"backupStorageClass":   item.BackupStorageClass,
			"temporaryVolumeReady": item.TemporaryVolumeReady,
			"preparationMessage":   item.PreparationMessage,
			"kind":                 item.Kind,
			"volume":               item.Volume,
			"pod":                  item.Pod,
			"node":                 item.Node,
			"diagnostics":          item.Diagnostics,
			"namespace":            item.Namespace,
			"startedAt":            item.StartedAt,
			"name":                 item.Name,
			"phase":                item.Phase,
			"bytesDone":            item.BytesDone,
			"totalBytes":           item.TotalBytes,
			"incrementalBytes":     item.IncrementalBytes,
			"incrementalKnown":     item.IncrementalKnown,
			"cacheStats":           item.CacheStats,
			"knownTotal":           item.KnownTotal,
			"message":              item.Message,
			"errorCode":            item.ErrorCode,
			"createdAt":            item.CreatedAt,
			"elapsedSeconds":       item.ElapsedSeconds,
		})
	}
	payload := map[string]any{
		"discoveryComplete":   progress.DiscoveryComplete,
		"discoveryCount":      progress.DiscoveryCount,
		"operation":           operation,
		"bytesDone":           progress.BytesDone,
		"totalBytes":          progress.TotalBytes,
		"incrementalBytes":    progress.IncrementalBytes,
		"incrementalCount":    progress.IncrementalCount,
		"knownTotal":          progress.KnownTotal,
		"allTotalsKnown":      progress.AllTotalsKnown,
		"knownTotalCount":     progress.KnownTotalCount,
		"unknownTotalCount":   progress.UnknownTotalCount,
		"percent":             percent,
		"speedBytesPerSecond": int64(speedBytesPerSecond),
		"etaSeconds":          etaSeconds,
		"itemCount":           len(progress.Items),
		"runningCount":        progress.RunningCount,
		"completedCount":      progress.Completed,
		"failedCount":         progress.FailedCount,
		"items":               items,
	}
	ready := len(progress.Items) > 0
	return payload, taskProgress, volumeProgressMessage(operation, progress, speedBytesPerSecond, etaSeconds, percent), ready
}

func preserveRestoreVolumeEvidence(progress *kube.VolumeProgress, samples []volumeProgressSample) map[string]kube.VolumeProgressItem {
	evidence := map[string]kube.VolumeProgressItem{}
	if len(samples) > 0 {
		for name, item := range samples[len(samples)-1].volumeEvidence {
			evidence[name] = item
		}
	}
	for index := range progress.Items {
		item := &progress.Items[index]
		if item.Kind != "DataDownload" {
			continue
		}
		if previous, ok := evidence[item.Name]; ok {
			if item.Node == "" {
				item.Node = previous.Node
			}
			if len(item.Diagnostics) < len(previous.Diagnostics) {
				item.Diagnostics = previous.Diagnostics
			}
		}
		evidence[item.Name] = *item
	}
	return evidence
}

func restorePreparationFailed(volumePayload map[string]any) bool {
	items, _ := volumePayload["items"].([]map[string]any)
	for _, item := range items {
		if item["errorCode"] == "RESTORE_TEMPORARY_VOLUME_UNAVAILABLE" {
			return true
		}
	}
	return false
}

func restoreVolumeFailureDetails(volumePayload map[string]any) (string, string) {
	code := "RESTORE_VOLUME_DATA_PATH_FAILED"
	message := "Volume data restore validation failed."
	if items, ok := volumePayload["items"].([]map[string]any); ok {
		for _, item := range items {
			phase := strings.TrimSpace(fmt.Sprint(item["phase"]))
			if item["errorCode"] != "RESTORE_TEMPORARY_VOLUME_UNAVAILABLE" && phase != "" && phase != "<nil>" && !strings.EqualFold(phase, "Failed") && !strings.EqualFold(phase, "FailedValidation") && !strings.EqualFold(phase, "Canceled") && !strings.EqualFold(phase, "PartiallyFailed") {
				continue
			}
			if itemCode := strings.TrimSpace(fmt.Sprint(item["errorCode"])); itemCode != "" && itemCode != "<nil>" {
				code = itemCode
			}
			if detail := strings.TrimSpace(fmt.Sprint(item["message"])); detail != "" && detail != "<nil>" {
				message = detail
				if strings.Contains(strings.ToLower(detail), "read-only file system") {
					code = "RESTORE_VOLUME_FILESYSTEM_READ_ONLY"
				}
				if code == "RESTORE_VOLUME_DATA_PATH_FAILED" && strings.Contains(strings.ToLower(detail), "exposing pod") {
					code = "RESTORE_VOLUME_EXPOSING_POD_FAILED"
				}
				for _, field := range []string{"namespace", "volume", "pod", "node"} {
					if value := strings.TrimSpace(fmt.Sprint(item[field])); value != "" && value != "<nil>" {
						message += fmt.Sprintf(" · %s: %s", field, value)
					}
				}
				if details, ok := item["diagnostics"].([]string); ok && len(details) > 0 {
					message += " · " + strings.Join(details, " · ")
				}
				break
			}
		}
	}
	return code, message
}

func (c *Client) attachBackupSizeStats(ctx context.Context, object kube.AppliedObject, payload map[string]any) {
	if object.Kind != "Backup" || payload == nil {
		return
	}
	storageLocation := backupStorageLocationFromPayload(payload)
	volumeProgress := wsMapFromAny(payload["volumeProgress"])
	volumeBytes, volumeAccuracy, _ := finalVolumeBytesFromProgress(volumeProgress)

	var objectStats kube.BackupObjectStats
	var objectStatsErr string
	var volumeInfoStatsErr string
	if c.statsReader != nil && storageLocation != "" {
		stats, err := c.statsReader.GetBackupObjectStats(ctx, object.Namespace, storageLocation, object.Name)
		if err != nil {
			objectStatsErr = err.Error()
		} else {
			objectStats = stats
		}
		infoStats, err := c.statsReader.GetBackupVolumeInfoStats(ctx, object.Namespace, storageLocation, object.Name)
		if err != nil {
			volumeInfoStatsErr = err.Error()
		} else {
			if infoStats.Accurate {
				volumeBytes = infoStats.VolumeBytes
				volumeAccuracy = "accurate"
			}
		}
	}

	metadataBytes := objectStats.MetadataPackageBytes
	uploadedMetadataBytes := metadataBytes
	uploadedVolumeBytes := volumeBytes
	volumeCount := int64FromAny(volumeProgress["itemCount"])
	incrementalKnownCount := int64FromAny(volumeProgress["incrementalCount"])
	_, volumeCountReported := volumeProgress["itemCount"]
	metadataOnly := volumeCountReported && volumeCount == 0 && volumeBytes == 0
	if metadataOnly {
		// A metadata-only backup has an exact logical volume size and volume
		// increment of zero; absence of volumes is not an unknown measurement.
		volumeBytes = 0
		uploadedVolumeBytes = 0
		volumeAccuracy = "accurate"
	} else if incrementalKnownCount > 0 {
		uploadedVolumeBytes = int64FromAny(volumeProgress["incrementalBytes"])
		if uploadedVolumeBytes < 0 {
			uploadedVolumeBytes = 0
		}
	}
	totalBytes := metadataBytes + volumeBytes
	uploadedBytes := uploadedMetadataBytes + uploadedVolumeBytes
	sizeStatus := "complete"
	if objectStatsErr != "" || volumeAccuracy != "accurate" {
		sizeStatus = "partial"
	}
	sizeWarnings := make([]map[string]any, 0, 2)
	if objectStatsErr != "" {
		sizeWarnings = append(sizeWarnings, map[string]any{
			"scope":   "restorePointSize.metadataBytes",
			"code":    "METADATA_SIZE_SCAN_FAILED",
			"message": objectStatsErr,
		})
	}
	if volumeInfoStatsErr != "" {
		sizeWarnings = append(sizeWarnings, map[string]any{
			"scope":   "restorePointSize.volumeBytes",
			"code":    "VOLUME_INFO_READ_FAILED",
			"message": volumeInfoStatsErr,
		})
	}
	if volumeAccuracy != "accurate" {
		sizeWarnings = append(sizeWarnings, map[string]any{
			"scope":   "restorePointSize.volumeBytes",
			"code":    "VOLUME_SIZE_NOT_ACCURATE",
			"message": "volume size was not available from Velero backup volume info",
		})
	}

	restorePointSize := map[string]any{
		"totalBytes":            totalBytes,
		"metadataBytes":         metadataBytes,
		"volumeBytes":           volumeBytes,
		"uploadedBytes":         uploadedBytes,
		"uploadedMetadataBytes": uploadedMetadataBytes,
		"uploadedVolumeBytes":   uploadedVolumeBytes,
		"volumeCount":           volumeCount,
		"incrementalKnownCount": incrementalKnownCount,
		"allIncrementalKnown":   metadataOnly || (volumeCount > 0 && incrementalKnownCount == volumeCount),
	}
	_ = objectStats
	payload["sizeStatus"] = sizeStatus
	if len(sizeWarnings) > 0 {
		payload["sizeWarnings"] = sizeWarnings
	}
	payload["restorePointSize"] = restorePointSize
	payload["sizeBytes"] = totalBytes
	delete(payload, "volumeProgress")
}

func sliceFromAny(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	default:
		return nil
	}
}

func backupStorageLocationFromPayload(payload map[string]any) string {
	if value, _ := payload["storageLocation"].(string); strings.TrimSpace(value) != "" {
		return value
	}
	manifest := mapFromAnyViaJSON(payload["manifest"])
	spec := wsMapFromAny(manifest["spec"])
	if value, _ := spec["storageLocation"].(string); strings.TrimSpace(value) != "" {
		return value
	}
	return ""
}

func backupPlanIDFromPayload(payload map[string]any) string {
	if value := stringFromAny(payload["planId"]); value != "" {
		return value
	}
	for _, labels := range []map[string]string{
		stringMapFromAny(payload["labels"]),
		stringMapFromAny(wsMapFromAny(payload["metadata"])["labels"]),
		stringMapFromAny(wsMapFromAny(wsMapFromAny(payload["manifest"])["metadata"])["labels"]),
	} {
		if value := strings.TrimSpace(labels["hypercdr.io/plan-id"]); value != "" {
			return value
		}
	}
	manifest := mapFromAnyViaJSON(payload["manifest"])
	metadata := mapFromAnyViaJSON(manifest["metadata"])
	labels := stringMapFromAny(metadata["labels"])
	if value := strings.TrimSpace(labels["hypercdr.io/plan-id"]); value != "" {
		return value
	}
	return ""
}

func backupNamePrefixForPlan(planID string) string {
	planID = strings.TrimSpace(planID)
	if planID == "" {
		return ""
	}
	if strings.HasPrefix(planID, "hcdr-") {
		return strings.ReplaceAll(planID, "-", "")
	}
	return "hcdr-" + strings.ReplaceAll(planID, "-", "")
}

func backupNamespacesFromPayload(payload map[string]any) []string {
	values := []string{}
	values = append(values, stringSliceFromAny(payload["includedNamespaces"])...)
	values = append(values, stringSliceFromAny(payload["sourceNamespaces"])...)
	values = append(values, stringSliceFromAny(wsMapFromAny(payload["spec"])["includedNamespaces"])...)
	manifest := mapFromAnyViaJSON(payload["manifest"])
	spec := mapFromAnyViaJSON(manifest["spec"])
	values = append(values, stringSliceFromAny(spec["includedNamespaces"])...)
	if value := stringFromAny(payload["sourceNamespace"]); value != "" {
		values = append(values, value)
	}
	for _, labels := range []map[string]string{
		stringMapFromAny(payload["labels"]),
		stringMapFromAny(wsMapFromAny(payload["metadata"])["labels"]),
		stringMapFromAny(mapFromAnyViaJSON(mapFromAnyViaJSON(payload["manifest"])["metadata"])["labels"]),
	} {
		if value := strings.TrimSpace(labels["hypercdr.io/source-namespace"]); value != "" {
			values = append(values, value)
		}
	}
	return uniqueStrings(values)
}

func volumeSizeAccuracy(volumeProgress map[string]any) string {
	if len(volumeProgress) == 0 {
		return "unknown"
	}
	if allKnown, _ := volumeProgress["allTotalsKnown"].(bool); allKnown {
		return "accurate"
	}
	if known, _ := volumeProgress["knownTotal"].(bool); known {
		return "partial"
	}
	return "estimated"
}

func finalVolumeBytesFromProgress(volumeProgress map[string]any) (int64, string, string) {
	if len(volumeProgress) == 0 {
		return 0, "unknown", "unavailable"
	}
	if allKnown, _ := volumeProgress["allTotalsKnown"].(bool); allKnown {
		if totalBytes := int64FromAny(volumeProgress["totalBytes"]); totalBytes > 0 {
			return totalBytes, "accurate", "veleroVolumeProgress"
		}
	}
	return 0, volumeSizeAccuracy(volumeProgress), "veleroVolumeProgress"
}

func wsMapFromAny(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	default:
		return map[string]any{}
	}
}

func mapFromAnyViaJSON(value any) map[string]any {
	if mapped := wsMapFromAny(value); len(mapped) > 0 {
		return mapped
	}
	if value == nil {
		return map[string]any{}
	}
	data, err := json.Marshal(value)
	if err != nil {
		return map[string]any{}
	}
	var mapped map[string]any
	if err := json.Unmarshal(data, &mapped); err != nil {
		return map[string]any{}
	}
	return mapped
}

func stringFromAny(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	default:
		return ""
	}
}

func stringMapFromAny(value any) map[string]string {
	switch typed := value.(type) {
	case map[string]string:
		return typed
	case map[string]any:
		out := make(map[string]string, len(typed))
		for key, raw := range typed {
			if value := stringFromAny(raw); value != "" {
				out[key] = value
			}
		}
		return out
	default:
		return map[string]string{}
	}
}

func stringSliceFromAny(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, raw := range typed {
			if value := stringFromAny(raw); value != "" {
				out = append(out, value)
			}
		}
		return out
	default:
		return nil
	}
}

func uniqueStrings(values []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func int64FromAny(value any) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int32:
		return int64(typed)
	case int64:
		return typed
	case float32:
		return int64(typed)
	case float64:
		return int64(typed)
	case json.Number:
		parsed, _ := typed.Int64()
		return parsed
	case string:
		var parsed int64
		if _, err := fmt.Sscan(strings.TrimSpace(typed), &parsed); err == nil {
			return parsed
		}
	}
	return 0
}

func estimateBytesPerSecond(samples []volumeProgressSample) float64 {
	if len(samples) < 2 {
		return 0
	}
	first := samples[0]
	last := samples[len(samples)-1]
	seconds := last.observed.Sub(first.observed).Seconds()
	if seconds <= 0 || last.bytesDone <= first.bytesDone {
		return 0
	}
	return float64(last.bytesDone-first.bytesDone) / seconds
}

func volumeProgressMessage(operation string, progress kube.VolumeProgress, speedBytesPerSecond float64, etaSeconds int64, percent int) string {
	if operation == "backup" {
		return "Backing up volume data: processed " + formatBytes(progress.BytesDone) + ". Per-volume sizes are estimates until backup completes."
	}
	verb := "Processing"
	if operation == "restore" {
		verb = "Restoring"
	}
	if progress.KnownTotal && progress.TotalBytes > 0 {
		message := verb + " volume data " + formatBytes(progress.BytesDone) + " / " + formatBytes(progress.TotalBytes)
		if percent > 0 {
			message += fmt.Sprintf(" (%d%%)", percent)
		}
		if speedBytesPerSecond > 0 {
			message += " at " + formatBytes(int64(speedBytesPerSecond)) + "/s"
		}
		if etaSeconds > 0 {
			message += ", about " + formatDuration(etaSeconds) + " remaining"
		}
		return message
	}
	if progress.BytesDone <= 0 {
		return "Volume data transfer is being prepared."
	}
	message := verb + " volume data " + formatBytes(progress.BytesDone)
	if speedBytesPerSecond > 0 {
		message += " at " + formatBytes(int64(speedBytesPerSecond)) + "/s"
	}
	return message
}

func formatBytes(value int64) string {
	const unit = 1024
	if value < unit {
		return fmt.Sprintf("%d B", value)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	amount := float64(value)
	for _, suffix := range units {
		amount = amount / unit
		if amount < unit {
			return fmt.Sprintf("%.1f %s", amount, suffix)
		}
	}
	return fmt.Sprintf("%.1f PiB", amount/unit)
}

func formatDuration(seconds int64) string {
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	minutes := seconds / 60
	if minutes < 60 {
		return fmt.Sprintf("%dm %ds", minutes, seconds%60)
	}
	hours := minutes / 60
	return fmt.Sprintf("%dh %dm", hours, minutes%60)
}

func progressFromElapsed(elapsed time.Duration) int {
	progress := 30 + int(elapsed/(15*time.Second))*10
	if progress > 85 {
		return 85
	}
	return progress
}

func cloneVeleroPayload(input map[string]any) map[string]any {
	output := make(map[string]any, len(input)+1)
	for key, value := range input {
		output[key] = value
	}
	return output
}

func (c *Client) sendVeleroBackupEvents(ctx context.Context) error {
	if c.backupReader == nil {
		return nil
	}
	if err := c.refreshScheduleBackupContext(ctx); err != nil {
		c.logger.Warn("failed to refresh local velero schedule context", "error", err)
	}
	backups, err := c.backupReader.ListVeleroBackups(ctx, c.cfg.Namespace, 100)
	if err != nil {
		return err
	}
	active := false
	for _, backup := range backups {
		if isHyperCDRBackup(backup.Labels) && c.labelsBelongToSourceCluster(backup.Labels) && isActiveBackupPhase(backup.Phase) {
			active = true
		}
	}
	c.observedActiveBackup.Store(active)
	for _, backup := range backups {
		if !isHyperCDRBackup(backup.Labels) {
			continue
		}
		if !c.shouldReportVeleroBackup(backup) {
			continue
		}
		if err := c.sendVeleroBackupEvent(backup); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) refreshScheduleBackupContext(ctx context.Context) error {
	if c.scheduleReader == nil {
		return nil
	}
	schedules, err := c.scheduleReader.ListVeleroSchedules(ctx, c.cfg.Namespace, 100)
	if err != nil {
		return err
	}
	c.backupContextMu.Lock()
	defer c.backupContextMu.Unlock()
	for _, schedule := range schedules {
		if !isHyperCDRBackup(schedule.Labels) {
			continue
		}
		if !c.labelsBelongToSourceCluster(schedule.Labels) {
			continue
		}
		if planID := strings.TrimSpace(schedule.Labels["hypercdr.io/plan-id"]); planID != "" {
			c.backupPlanIDs[planID] = struct{}{}
			_ = c.ledger.remember("", "", planID)
		}
		if taskID := strings.TrimSpace(schedule.Labels["hypercdr.io/task-id"]); taskID != "" {
			c.backupTaskIDs[taskID] = struct{}{}
			_ = c.ledger.remember(taskID, "", "")
		}
		if commandID := strings.TrimSpace(schedule.Labels["hypercdr.io/command-id"]); commandID != "" {
			c.backupCommandIDs[commandID] = struct{}{}
			_ = c.ledger.remember("", commandID, "")
		}
	}
	return nil
}

func (c *Client) markBackupContext(task protocol.TaskDispatchPayload) {
	c.backupContextMu.Lock()
	defer c.backupContextMu.Unlock()
	if task.TaskID != "" {
		c.backupTaskIDs[task.TaskID] = struct{}{}
	}
	if task.CommandID != "" {
		c.backupCommandIDs[task.CommandID] = struct{}{}
	}
	if task.Backup != nil && strings.TrimSpace(task.Backup.PlanID) != "" {
		c.backupPlanIDs[strings.TrimSpace(task.Backup.PlanID)] = struct{}{}
	}
	_ = c.ledger.remember(task.TaskID, task.CommandID, backupTaskPlanID(task))
}

func (c *Client) shouldReportVeleroBackup(backup kube.VeleroBackupSummary) bool {
	labels := backup.Labels
	if !c.labelsBelongToSourceCluster(labels) {
		return false
	}

	taskID := strings.TrimSpace(labels["hypercdr.io/task-id"])
	commandID := strings.TrimSpace(labels["hypercdr.io/command-id"])
	planID := strings.TrimSpace(labels["hypercdr.io/plan-id"])
	c.backupContextMu.RLock()
	defer c.backupContextMu.RUnlock()
	if taskID != "" {
		if _, ok := c.backupTaskIDs[taskID]; ok {
			return true
		}
		if c.ledger.hasTask(taskID) {
			return true
		}
	}
	if commandID != "" {
		if _, ok := c.backupCommandIDs[commandID]; ok {
			return true
		}
		if c.ledger.hasCommand(commandID) {
			return true
		}
	}
	if planID != "" {
		if _, ok := c.backupPlanIDs[planID]; ok {
			return true
		}
		if c.ledger.hasPlan(planID) {
			return true
		}
	}
	return false
}

func (c *Client) labelsBelongToSourceCluster(labels map[string]string) bool {
	sourceClusterID := strings.TrimSpace(labels["hypercdr.io/source-cluster-id"])
	return sourceClusterID != "" && sourceClusterID == c.cfg.ClusterID
}

func backupTaskPlanID(task protocol.TaskDispatchPayload) string {
	if task.Backup != nil {
		return strings.TrimSpace(task.Backup.PlanID)
	}
	return ""
}

func ensureSourceClusterLabel(labels map[string]string, clusterID string) {
	if labels == nil || strings.TrimSpace(clusterID) == "" {
		return
	}
	labels["hypercdr.io/source-cluster-id"] = clusterID
}

func (c *Client) sendVeleroBackupEvent(backup kube.VeleroBackupSummary) error {
	samples := c.backupSamples[backup.Name]
	volumePayload, volumeProgress, volumeMessage, _ := c.buildVolumeProgressPayload(context.Background(), kube.AppliedObject{
		APIVersion: "velero.io/v1",
		Kind:       "Backup",
		Namespace:  backup.Namespace,
		Name:       backup.Name,
	}, &samples)
	c.backupSamples[backup.Name] = samples

	progress := backupProgressPercent(backup)
	if volumeProgress > progress {
		progress = volumeProgress
	}
	if isTerminalBackupPhase(backup.Phase) {
		progress = 100
	}
	message := backupEventMessage(backup)
	if volumeMessage != "" && backup.Phase == "InProgress" {
		message = volumeMessage
	}
	velero := map[string]any{
		"kind":               "Backup",
		"name":               backup.Name,
		"namespace":          backup.Namespace,
		"phase":              backup.Phase,
		"resourceVersion":    backup.ResourceVersion,
		"storageLocation":    backup.StorageLocation,
		"includedNamespaces": backup.IncludedNamespaces,
		"labels":             backup.Labels,
		"createdAt":          backup.CreatedAt,
		"startedAt":          backup.StartedAt,
		"completedAt":        backup.CompletedAt,
		"itemsTotal":         backup.ItemsTotal,
		"itemsDone":          backup.ItemsDone,
		"errors":             backup.Errors,
		"warnings":           backup.Warnings,
	}
	if volumePayload != nil {
		velero["volumeProgress"] = volumePayload
	}
	signature := fmt.Sprintf("%s|%s|%d", backup.Phase, backup.ResourceVersion, progress)
	if volumePayload != nil {
		signature = fmt.Sprintf("%s|%v|%v|%v", signature, volumePayload["bytesDone"], volumePayload["totalBytes"], volumePayload["etaSeconds"])
		items, _ := volumePayload["items"].([]map[string]any)
		states := make([]string, 0, len(items))
		for _, item := range items {
			states = append(states, fmt.Sprintf("%v/preparation/%v/%v/%v", item["name"], item["snapshotReady"], item["temporaryVolumeReady"], item["preparationMessage"]))
			states = append(states, fmt.Sprintf("%v/%v/%v/%v/%v/%v/%v", item["kind"], item["name"], item["phase"], item["startedAt"], item["knownTotal"], item["bytesDone"], item["totalBytes"]))
			if stats, err := json.Marshal(item["cacheStats"]); err == nil {
				states = append(states, fmt.Sprintf("%v/%s", item["name"], stats))
			}
		}
		slices.Sort(states)
		signature += fmt.Sprintf("|%v|%v|", volumePayload["discoveryComplete"], volumePayload["discoveryCount"]) + strings.Join(states, "|")
	}
	if c.backupEvents[backup.Name] == signature {
		return nil
	}
	eventType := backupEventType(backup.Phase)
	event := protocol.NewMessage(protocol.MessageKindEvent, protocol.MessageAgentVeleroEvent, c.cfg.ClusterID, c.cfg.AgentID, protocol.VeleroEventPayload{
		AckRequired:        eventType == "backup_completed" || eventType == "backup_failed",
		EventType:          backupEventType(backup.Phase),
		BackupName:         backup.Name,
		Namespace:          backup.Namespace,
		PlanID:             backup.Labels["hypercdr.io/plan-id"],
		TaskID:             backup.Labels["hypercdr.io/task-id"],
		CommandID:          backup.Labels["hypercdr.io/command-id"],
		SourceClusterID:    backup.Labels["hypercdr.io/source-cluster-id"],
		SourceNamespace:    backup.Labels["hypercdr.io/source-namespace"],
		ScheduleName:       backup.Labels["velero.io/schedule-name"],
		Phase:              backup.Phase,
		Progress:           progress,
		Message:            message,
		ResourceVersion:    backup.ResourceVersion,
		StorageLocation:    backup.StorageLocation,
		IncludedNamespaces: backup.IncludedNamespaces,
		StartedAt:          backup.StartedAt,
		CompletedAt:        backup.CompletedAt,
		Labels:             backup.Labels,
		Velero:             velero,
	})
	if event.Payload.AckRequired {
		if err := c.sendReliableEvent(event); err != nil {
			return err
		}
	} else if err := c.writeJSON(event); err != nil {
		return err
	}
	c.backupEvents[backup.Name] = signature
	return nil
}

func (c *Client) findConflictingActiveBackup(ctx context.Context, task protocol.TaskDispatchPayload, manifest velero.BackupManifest) (kube.VeleroBackupSummary, bool, error) {
	if c.backupReader == nil || task.Backup == nil {
		return kube.VeleroBackupSummary{}, false, nil
	}
	backups, err := c.backupReader.ListVeleroBackups(ctx, c.cfg.Namespace, 100)
	if err != nil {
		return kube.VeleroBackupSummary{}, false, err
	}
	planID := strings.TrimSpace(task.Backup.PlanID)
	if planID == "" {
		return kube.VeleroBackupSummary{}, false, nil
	}
	for _, backup := range backups {
		if backup.Name == manifest.Metadata.Name || !isActiveBackupPhase(backup.Phase) {
			continue
		}
		if backup.Labels["hypercdr.io/plan-id"] == planID {
			if c.cleanupTerminalBackupConflict(ctx, backup) {
				continue
			}
			return backup, true, nil
		}
	}
	return kube.VeleroBackupSummary{}, false, nil
}

// cleanupTerminalBackupConflict removes only a HyperCDR Backup whose original
// task has already reached a platform-acknowledged terminal state. This closes
// the failure window where an API outage lets the platform time out while
// Velero leaves the Backup CR in InProgress forever, blocking every later sync.
func (c *Client) cleanupTerminalBackupConflict(ctx context.Context, backup kube.VeleroBackupSummary) bool {
	if !isHyperCDRBackup(backup.Labels) {
		return false
	}
	taskID := strings.TrimSpace(backup.Labels["hypercdr.io/task-id"])
	if taskID == "" || !c.ledger.isTerminalAcked(taskID) {
		return false
	}
	deleter, ok := c.applier.(kube.ObjectDeleter)
	if !ok || deleter == nil {
		return false
	}
	cleanupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if canceler, ok := c.applier.(kube.BackupVolumeCanceler); ok && canceler != nil {
		if err := canceler.CancelBackupVolumeOperations(cleanupCtx, backup.Namespace, backup.Name); err != nil {
			c.logger.Warn("failed to cancel stale terminal backup volume operations", "backup", backup.Name, "task_id", taskID, "error", err)
			return false
		}
	}
	if err := deleter.DeleteObject(cleanupCtx, kube.AppliedObject{APIVersion: "velero.io/v1", Kind: "Backup", Namespace: backup.Namespace, Name: backup.Name}); err != nil {
		c.logger.Warn("failed to delete stale terminal Backup CR", "backup", backup.Name, "task_id", taskID, "error", err)
		return false
	}
	c.logger.Warn("removed stale Backup CR for platform-acknowledged terminal task", "backup", backup.Name, "task_id", taskID, "phase", backup.Phase)
	return true
}

func (c *Client) findActiveBackupNameForCancel(ctx context.Context, planID string) (string, bool, error) {
	if c.backupReader == nil {
		return "", false, nil
	}
	planID = strings.TrimSpace(planID)
	if planID == "" {
		return "", false, nil
	}
	backups, err := c.backupReader.ListVeleroBackups(ctx, c.cfg.Namespace, 100)
	if err != nil {
		return "", false, err
	}
	var latest kube.VeleroBackupSummary
	for _, backup := range backups {
		if backup.Labels["hypercdr.io/plan-id"] != planID || !isActiveBackupPhase(backup.Phase) {
			continue
		}
		if latest.Name == "" || backup.CreatedAt.After(latest.CreatedAt) {
			latest = backup
		}
	}
	if latest.Name == "" {
		return "", false, nil
	}
	return latest.Name, true, nil
}

func isHyperCDRBackup(labels map[string]string) bool {
	if labels == nil {
		return false
	}
	return labels["hypercdr.io/managed-by"] == "hypercdr" || labels["hypercdr.io/plan-id"] != ""
}

func isActiveBackupPhase(phase string) bool {
	switch phase {
	case "", "New", "InProgress", "WaitingForPluginOperations", "WaitingForPluginOperationsPartiallyFailed", "Finalizing":
		return true
	default:
		return false
	}
}

func stringSliceContains(values []string, needle string) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}

func manifestItemProgress(status kube.ManifestStatus) int {
	percent := manifestItemProgressPercent(status)
	if percent > 99 && !isTerminalBackupPhase(status.Phase) && !isTerminalRestorePhase(status.Phase) {
		return 99
	}
	return percent
}

func manifestItemProgressPercent(status kube.ManifestStatus) int {
	if status.ItemsTotal <= 0 || status.ItemsDone <= 0 {
		return 0
	}
	percent := int((status.ItemsDone * 100) / status.ItemsTotal)
	if percent > 100 {
		return 100
	}
	return percent
}

func backupProgressPercent(backup kube.VeleroBackupSummary) int {
	if backup.ItemsTotal > 0 && backup.ItemsDone > 0 {
		percent := int((backup.ItemsDone * 100) / backup.ItemsTotal)
		if percent > 99 && !isTerminalBackupPhase(backup.Phase) {
			return 99
		}
		return percent
	}
	switch backup.Phase {
	case "New", "":
		return 5
	case "InProgress":
		return 25
	default:
		if isTerminalBackupPhase(backup.Phase) {
			return 100
		}
		return 10
	}
}

func backupEventType(phase string) string {
	switch phase {
	case "Completed":
		return "backup_completed"
	case "Failed", "FailedValidation", "PartiallyFailed", "Canceled":
		return "backup_failed"
	case "InProgress":
		return "backup_progress"
	default:
		return "backup_started"
	}
}

func backupEventMessage(backup kube.VeleroBackupSummary) string {
	if backup.ItemsTotal > 0 {
		return fmt.Sprintf("Velero backup %s: %d / %d items", backup.Phase, backup.ItemsDone, backup.ItemsTotal)
	}
	if backup.Phase == "" {
		return "Velero backup observed"
	}
	return "Velero backup " + backup.Phase
}

func isTerminalBackupPhase(phase string) bool {
	switch phase {
	case "Completed", "PartiallyFailed", "Failed", "FailedValidation", "Canceled":
		return true
	default:
		return false
	}
}

func isTerminalRestorePhase(phase string) bool {
	switch phase {
	case "Completed", "PartiallyFailed", "Failed", "FailedValidation", "Canceled":
		return true
	default:
		return false
	}
}

func (c *Client) sendTaskAccepted(task protocol.TaskDispatchPayload) error {
	if c.ledger.abortRequested(task.TaskID) {
		return context.Canceled
	}
	if err := c.ledger.remember(task.TaskID, task.CommandID, backupTaskPlanID(task)); err != nil {
		return err
	}
	message := protocol.NewMessage(protocol.MessageKindResponse, protocol.MessageAgentTaskAccepted, c.cfg.ClusterID, c.cfg.AgentID, protocol.TaskAcceptedPayload{
		AckMessageID: task.RequestMessageID,
		AckType:      protocol.MessagePlatformTaskDispatch,
		TaskID:       task.TaskID,
		CommandID:    task.CommandID,
		AcceptedAt:   time.Now().UTC(),
	})
	return c.writeJSON(message)
}

func (c *Client) sendTaskProgress(task protocol.TaskDispatchPayload, veleroPayload map[string]any, progress int, text string) error {
	veleroPayload = c.withNamespaceOwnership(task, veleroPayload)
	if c.ledger.abortRequested(task.TaskID) {
		return context.Canceled
	}
	if isRecoveryTask(task.Type) {
		progress = recoveryTransferPercent(veleroPayload)
	}
	veleroPayload = withRecoveryStages(task, veleroPayload, progress, "running", "", text)
	metrics := taskProgressMetrics(veleroPayload)
	sizeProgress := sizeProgressV2(task, veleroPayload, metrics)
	if sizeProgress != nil {
		c.progressMu.Lock()
		c.progressSequence[task.TaskID]++
		sizeProgress.Sequence = c.progressSequence[task.TaskID]
		c.progressMu.Unlock()
	}
	message := protocol.NewMessage(protocol.MessageKindEvent, protocol.MessageAgentTaskProgress, c.cfg.ClusterID, c.cfg.AgentID, protocol.TaskProgressPayload{
		AckRequired:         false,
		TaskID:              task.TaskID,
		CommandID:           task.CommandID,
		Status:              "running",
		Progress:            progress,
		TotalBytes:          metrics.totalBytes,
		SyncedBytes:         metrics.syncedBytes,
		SpeedBytesPerSecond: metrics.speedBytesPerSecond,
		Percent:             metrics.percent,
		EtaSeconds:          metrics.etaSeconds,
		Message:             text,
		Velero:              veleroPayload,
		SizeProgressV2:      sizeProgress,
	})
	return c.writeJSON(message)
}

func sizeProgressV2(task protocol.TaskDispatchPayload, veleroPayload map[string]any, metrics taskProgressMetricSet) *protocol.SizeProgressV2 {
	volume := wsMapFromAny(veleroPayload["volumeProgress"])
	if len(volume) == 0 {
		return nil
	}
	operation := "backup"
	if isRecoveryTask(task.Type) {
		operation = "restore"
	}
	phase := ""
	if value, ok := veleroPayload["phase"].(string); ok {
		phase = strings.TrimSpace(value)
	}
	if phase == "" {
		status := wsMapFromAny(veleroPayload["status"])
		phase, _ = status["phase"].(string)
	}
	return &protocol.SizeProgressV2{
		SchemaVersion: 2, Operation: operation, Phase: phase,
		ProcessedBytes: metrics.syncedBytes, TotalBytes: metrics.totalBytes, TotalKnown: metrics.totalBytes > 0,
		BytesPerSecond: metrics.speedBytesPerSecond, EtaSeconds: metrics.etaSeconds,
		TotalVolumes: intFromAny(volume["itemCount"]), RunningVolumes: intFromAny(volume["runningCount"]),
		CompletedVolumes: intFromAny(volume["completedCount"]), FailedVolumes: intFromAny(volume["failedCount"]),
		ObservedAt: time.Now().UTC(),
	}
}

type taskProgressMetricSet struct {
	totalBytes          int64
	syncedBytes         int64
	speedBytesPerSecond float64
	percent             float64
	etaSeconds          int64
}

func intFromAny(value any) int {
	return int(int64FromAny(value))
}

func isBackupTask(taskType string) bool {
	return strings.EqualFold(strings.TrimSpace(taskType), "backup")
}

func taskProgressMetrics(veleroPayload map[string]any) taskProgressMetricSet {
	volumeProgress := wsMapFromAny(veleroPayload["volumeProgress"])
	if len(volumeProgress) == 0 {
		return taskProgressMetricSet{}
	}
	knownTotal, _ := volumeProgress["knownTotal"].(bool)
	allTotalsKnown, _ := volumeProgress["allTotalsKnown"].(bool)
	totalBytes := int64FromAny(volumeProgress["totalBytes"])
	syncedBytes := int64FromAny(volumeProgress["bytesDone"])
	if !knownTotal || !allTotalsKnown || totalBytes <= 0 {
		totalBytes = 0
	}
	percent := float64(0)
	if knownTotal && allTotalsKnown && totalBytes > 0 {
		percent = float64(syncedBytes) * 100 / float64(totalBytes)
		if percent > 100 {
			percent = 100
		}
	}
	return taskProgressMetricSet{
		totalBytes:          totalBytes,
		syncedBytes:         syncedBytes,
		speedBytesPerSecond: float64(int64FromAny(volumeProgress["speedBytesPerSecond"])),
		percent:             percent,
		etaSeconds:          int64FromAny(volumeProgress["etaSeconds"]),
	}
}

func (c *Client) sendTaskCompleted(task protocol.TaskDispatchPayload, veleroPayload map[string]any, text string) error {
	veleroPayload = c.withNamespaceOwnership(task, veleroPayload)
	if c.ledger.abortRequested(task.TaskID) {
		return context.Canceled
	}
	if task.Type == "backup" && task.Backup != nil && task.Backup.DataProtectionMode == "snapshot-crash-consistent" {
		verified, err := c.verifiedSnapshotCompletion(task, veleroPayload)
		if err != nil {
			if c.taskContext(task).Err() != nil {
				return c.taskContext(task).Err()
			}
			return c.sendTaskFailedWithDetails(task, "SNAPSHOT_COMPLETION_UNPROVEN", err.Error(), map[string]any{"requestedConsistency": "snapshot-crash-consistent"})
		}
		veleroPayload = verified
	}
	switch task.Type {
	case "cache-settings", "cache-cleanup", "agent-upgrade", "velero-upgrade", "oadp-upgrade":
		c.requestRuntimeRefresh()
	}
	veleroPayload = withRecoveryStages(task, veleroPayload, 100, "succeeded", "", text)
	message := protocol.NewMessage(protocol.MessageKindEvent, protocol.MessageAgentTaskCompleted, c.cfg.ClusterID, c.cfg.AgentID, protocol.TaskCompletedPayload{
		AckRequired:   true,
		TaskID:        task.TaskID,
		CommandID:     task.CommandID,
		Status:        "succeeded",
		Operation:     task.Type,
		Progress:      100,
		Message:       text,
		Velero:        veleroPayload,
		SizeMetricsV2: sizeMetricsV2(task, veleroPayload),
	})
	return c.sendReliableEvent(message)
}

func sizeMetricsV2(task protocol.TaskDispatchPayload, veleroPayload map[string]any) *protocol.SizeMetricsV2 {
	if !isBackupTask(task.Type) {
		return nil
	}
	size := wsMapFromAny(veleroPayload["restorePointSize"])
	if len(size) == 0 {
		size = wsMapFromAny(veleroPayload["size"])
	}
	if len(size) == 0 {
		return nil
	}
	logicalVolume := int64FromAny(size["volumeBytes"])
	newVolume := int64FromAny(size["uploadedVolumeBytes"])
	logicalTotal := int64FromAny(size["totalBytes"])
	newTotal := int64FromAny(size["uploadedBytes"])
	itemCount := intFromAny(size["volumeCount"])
	knownCount := intFromAny(size["incrementalKnownCount"])
	allKnown, hasAllKnown := size["allIncrementalKnown"].(bool)
	if !hasAllKnown {
		allKnown = itemCount == 0 || knownCount == itemCount
	}
	reuse := protocol.SizeReuseV2{Status: "unavailable"}
	if allKnown && logicalTotal > 0 {
		reuse.Status = "available"
		// Reuse is an end-user recovery-point metric, so its numerator and
		// denominator use the same overall-data scope: Kubernetes metadata plus
		// persistent volume data. Volume-only reuse remains available through
		// Logical.VolumeBytes and NewData.VolumeBytes when deeper diagnosis is
		// needed.
		reuse.Ratio = 1 - float64(newTotal)/float64(logicalTotal)
		if reuse.Ratio < 0 {
			reuse.Ratio = 0
		}
		if reuse.Ratio > 1 {
			reuse.Ratio = 1
		}
	}
	repository := wsMapFromAny(veleroPayload["planStorageSize"])
	status := strings.TrimSpace(fmt.Sprint(veleroPayload["sizeStatus"]))
	if status == "" {
		status = "complete"
	}
	return &protocol.SizeMetricsV2{
		SchemaVersion: 2, Operation: "backup", MeasurementStatus: status,
		Logical:         protocol.SizeValueV2{TotalBytes: logicalTotal, MetadataBytes: int64FromAny(size["metadataBytes"]), VolumeBytes: logicalVolume, Known: logicalTotal > 0},
		NewData:         protocol.SizeValueV2{TotalBytes: newTotal, MetadataBytes: int64FromAny(size["uploadedMetadataBytes"]), VolumeBytes: newVolume, Known: allKnown},
		AllVolumesKnown: allKnown, Reuse: reuse,
		Repository: protocol.SizeRepositoryV2{StoredBytes: int64FromAny(repository["totalBytes"]), MetadataBytes: int64FromAny(repository["metadataBytes"]), KopiaBytes: int64FromAny(repository["kopiaBytes"]), Known: int64FromAny(repository["totalBytes"]) > 0, MeasuredAt: time.Now().UTC()},
		Quality:    protocol.SizeQualityV2{LogicalVolumeSource: "veleroBackupVolumeInfo", NewVolumeDataSource: "veleroIncrementalBytes", RepositorySource: "objectStorePrefixScan", LogicalAccuracy: "exact", NewDataAccuracy: map[bool]string{true: "exact", false: "unavailable"}[allKnown], RepositoryAccuracy: "measured"},
		MeasuredAt: time.Now().UTC(),
	}
}

func (c *Client) sendTaskFailed(task protocol.TaskDispatchPayload, code string, text string) error {
	return c.sendTaskFailedWithDetails(task, code, text, nil)
}

func (c *Client) sendTaskFailedWithDetails(task protocol.TaskDispatchPayload, code string, text string, details map[string]any) error {
	details = c.withNamespaceOwnership(task, details)
	c.taskRunMu.Lock()
	sessionClosed := c.taskRunsClosed
	c.taskRunMu.Unlock()
	if sessionClosed {
		return context.Canceled
	}
	if c.ledger.abortRequested(task.TaskID) {
		return context.Canceled
	}
	if task.Type == "backup" {
		code, details = backupFailureDetails(code, text, details)
	}
	if task.Type == "backup" && task.Backup != nil && task.Backup.DataProtectionMode == "snapshot-crash-consistent" {
		if canceler, ok := c.applier.(interface {
			RequestSnapshotBackupCancellation(context.Context, string, string, string, string) error
		}); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := canceler.RequestSnapshotBackupCancellation(ctx, c.cfg.Namespace, task.Backup.VeleroBackupName, task.TaskID, task.CommandID)
			cancel()
			if err != nil && c.logger != nil {
				c.logger.Warn("failed to request snapshot operation cancellation", "task_id", task.TaskID, "error", err)
			}
		}
	}
	if isRecoveryTask(task.Type) {
		if details == nil {
			details = map[string]any{}
		} else {
			details = cloneVeleroPayload(details)
		}
		veleroPayload := wsMapFromAny(details["velero"])
		details["velero"] = withRecoveryStages(task, veleroPayload, 0, "failed", code, text)
	}
	message := protocol.NewMessage(protocol.MessageKindEvent, protocol.MessageAgentTaskFailed, c.cfg.ClusterID, c.cfg.AgentID, protocol.TaskFailedPayload{
		AckRequired: true,
		TaskID:      task.TaskID,
		CommandID:   task.CommandID,
		ErrorCode:   code,
		Message:     text,
		Details:     details,
	})
	return c.sendReliableEvent(message)
}

// Recovery stages use observed evidence rather than weighted percentages.
func recoveryResourcesComplete(payload map[string]any) bool {
	if displayEvidenceValue(payload["readinessStage"]) != "" || displayEvidenceValue(payload["imageMappingStage"]) != "" {
		return true
	}
	status := wsMapFromAny(payload["status"])
	phase := displayEvidenceValue(status["phase"])
	if phase == "Completed" || phase == "PartiallyFailed" {
		return true
	}
	counts := wsMapFromAny(wsMapFromAny(status["raw"])["progress"])
	total := int64FromAny(counts["totalItems"])
	return total > 0 && int64FromAny(counts["itemsRestored"]) >= total
}
func recoveryDataComplete(payload map[string]any) bool {
	if displayEvidenceValue(payload["readinessStage"]) != "" || displayEvidenceValue(payload["imageMappingStage"]) != "" {
		return true
	}
	volume := wsMapFromAny(payload["volumeProgress"])
	count := int64FromAny(volume["itemCount"])
	return count > 0 && int64FromAny(volume["completedCount"]) == count && int64FromAny(volume["failedCount"]) == 0
}
func recoveryTransferPercent(payload map[string]any) int {
	volume := wsMapFromAny(payload["volumeProgress"])
	total := int64FromAny(volume["totalBytes"])
	done := int64FromAny(volume["bytesDone"])
	if volume["allTotalsKnown"] != true || total <= 0 {
		return 0
	}
	return int(max(int64(0), min(int64(100), done*100/total)))
}

func withRecoveryStages(task protocol.TaskDispatchPayload, payload map[string]any, _ int, outcome string, errorCode string, message string) map[string]any {
	if !isRecoveryTask(task.Type) {
		return payload
	}
	result := cloneVeleroPayload(payload)
	status := func(id string) string {
		switch outcome {
		case "succeeded":
			if id == "restoring_data" && task.Restore != nil && task.Restore.ContentCatalogLoaded && !task.Restore.PersistentDataExpected {
				return "not_applicable"
			}
			if id == "waiting_for_workloads" && task.Restore != nil && !task.Restore.WaitForWorkloads {
				return "skipped"
			}
			if id == "application_validation" && (task.Restore == nil || !task.Restore.RunValidation) {
				return "skipped"
			}
			return "succeeded"
		case "failed":
			return recoveryFailureStageStatus(id, errorCode)
		}
		readinessStage := displayEvidenceValue(result["readinessStage"])
		switch id {
		case "preparing_restore":
			if len(wsMapFromAny(result["status"])) == 0 && len(wsMapFromAny(result["volumeProgress"])) == 0 && !recoveryResourcesComplete(result) {
				return "running"
			}
			return "succeeded"
		case "restoring_resources":
			if len(wsMapFromAny(result["status"])) == 0 && !recoveryResourcesComplete(result) {
				return "pending"
			}
			if recoveryResourcesComplete(result) {
				return "succeeded"
			}
			return "running"
		case "restoring_data":
			if recoveryDataComplete(result) {
				return "succeeded"
			}
			if len(wsMapFromAny(result["volumeProgress"])) > 0 {
				return "running"
			}
			return "pending"
		case "waiting_for_workloads":
			if readinessStage == "skipped" {
				return "skipped"
			}
			if readinessStage == "succeeded" {
				return "succeeded"
			}
			if readinessStage == "started" {
				return "running"
			}
			return "pending"
		case "application_validation":
			validationStage := displayEvidenceValue(result["applicationValidationStage"])
			if validationStage != "" {
				return validationStage
			}
			return "pending"
		default:
			return "pending"
		}
	}
	definitions := []struct {
		id   string
		name string
	}{
		{"preparing_restore", "Preparing Restore"},
		{"restoring_resources", "Restoring Kubernetes Resources"},
		{"restoring_data", "Restoring Persistent Data"},
		{"waiting_for_workloads", "Waiting for Workloads"},
		{"application_validation", "Validating Application"},
		{"finalizing_drill", "Finalizing Drill"},
	}
	stages := make([]map[string]any, 0, len(definitions))
	for _, definition := range definitions {
		stage := map[string]any{"id": definition.id, "name": definition.name, "status": status(definition.id)}
		stage["updatedAt"] = time.Now().UTC().Format(time.RFC3339)
		if stage["status"] == "failed" {
			stage["errorCode"] = errorCode
			stage["message"] = message
		}
		if evidence := recoveryStageEvidence(definition.id, result); len(evidence) > 0 {
			stage["evidence"] = evidence
		}
		stages = append(stages, stage)
	}
	result["recoveryStages"] = stages
	return result
}

func recoveryStageEvidence(stageID string, payload map[string]any) []string {
	evidence := []string{}
	switch stageID {
	case "restoring_resources":
		status := wsMapFromAny(payload["status"])
		if phase := displayEvidenceValue(status["phase"]); phase != "" {
			evidence = append(evidence, "Velero Restore phase: "+phase)
		}
		if raw := wsMapFromAny(status["raw"]); len(raw) > 0 {
			if restored := displayEvidenceValue(raw["itemsRestored"]); restored != "" {
				evidence = append(evidence, "Resources restored: "+restored)
			}
		}
	case "restoring_data":
		volume := wsMapFromAny(payload["volumeProgress"])
		if total := displayEvidenceValue(volume["totalBytes"]); total != "" {
			evidence = append(evidence, "Persistent bytes: "+total)
		}
	case "waiting_for_workloads":
		readiness := wsMapFromAny(payload["readiness"])
		if namespace := displayEvidenceValue(readiness["namespace"]); namespace != "" {
			evidence = append(evidence, "Target namespace: "+namespace)
		}
	case "application_validation":
		validation := wsMapFromAny(payload["applicationValidation"])
		if message := displayEvidenceValue(validation["message"]); message != "" {
			evidence = append(evidence, message)
		}
	}
	return evidence
}

func displayEvidenceValue(value any) string {
	if value == nil {
		return ""
	}
	result := strings.TrimSpace(fmt.Sprint(value))
	if result == "<nil>" {
		return ""
	}
	return result
}

func recoveryFailureStageStatus(stageID string, errorCode string) string {
	failureStage := "preparing_restore"
	switch {
	case strings.Contains(errorCode, "WORKLOAD") || strings.Contains(errorCode, "READINESS"):
		failureStage = "waiting_for_workloads"
	case strings.Contains(errorCode, "VOLUME") || strings.Contains(errorCode, "PVC") || strings.Contains(errorCode, "DATA_PATH") || errorCode == "RESTORE_VELERO_STALLED":
		failureStage = "restoring_data"
	case errorCode == "RESTORE_FAILED" || strings.Contains(errorCode, "STATUS"):
		failureStage = "restoring_resources"
	}
	order := map[string]int{
		"preparing_restore": 0, "restoring_resources": 1, "restoring_data": 2,
		"waiting_for_workloads": 3, "application_validation": 4, "finalizing_drill": 5,
	}
	if stageID == failureStage {
		return "failed"
	}
	if order[stageID] < order[failureStage] {
		return "succeeded"
	}
	return "pending"
}

func isRecoveryTask(taskType string) bool {
	switch taskType {
	case "restore", "drill", "takeover", "failback":
		return true
	default:
		return false
	}
}

func backupVeleroPayload(manifest velero.BackupManifest, includeManifest bool) map[string]any {
	payload := manifestPayload(manifest.Kind, manifest.Metadata.Name, manifest.Metadata.Namespace)
	if includeManifest {
		payload["manifest"] = manifest
	}
	return payload
}

func restoreVeleroPayload(manifest velero.RestoreManifest, includeManifest bool) map[string]any {
	payload := manifestPayload(manifest.Kind, manifest.Metadata.Name, manifest.Metadata.Namespace)
	if includeManifest {
		payload["manifest"] = manifest
	}
	return payload
}

func storageVeleroPayload(manifest velero.BackupStorageLocationManifest, includeManifest bool) map[string]any {
	payload := manifestPayload(manifest.Kind, manifest.Metadata.Name, manifest.Metadata.Namespace)
	if includeManifest {
		payload["manifest"] = manifest
	}
	return payload
}

func manifestPayload(kind string, name string, namespace string) map[string]any {
	payload := map[string]any{
		"kind":      kind,
		"name":      name,
		"namespace": namespace,
	}
	return payload
}

func (c *Client) sendInventory(full bool) error {
	return c.collectAndSendInventory(full, false)
}

func (c *Client) collectAndSendInventory(full bool, onlyChanged bool) error {
	c.inventoryCollectionMu.Lock()
	defer c.inventoryCollectionMu.Unlock()
	var snapshot inventory.Snapshot
	var err error
	if collector, ok := c.collector.(interface {
		CollectPeriodic() (inventory.Snapshot, error)
	}); onlyChanged && ok {
		snapshot, err = collector.CollectPeriodic()
	} else {
		snapshot, err = c.collector.Collect()
	}
	if err != nil {
		return err
	}
	snapshot.Report.Full = full
	c.inventoryMu.Lock()
	unchanged := onlyChanged && snapshot.Hash == c.lastInventory.Hash
	c.lastInventory = snapshot
	c.inventoryMu.Unlock()
	if unchanged {
		return nil
	}
	return c.writeInventory(snapshot.Report)
}

func (c *Client) writeInventory(report protocol.InventoryReportPayload) error {
	// Cluster capabilities are intentionally sent only for an explicit DR
	// readiness scan. Periodic inventory remains small and does not publish
	// cluster-wide API discovery data.
	if report.Scope != "capabilities" {
		report.APIResources = nil
		report.NamespaceAPIs = nil
		report.Capabilities = nil
	}
	report.Velero.RecentBackups = c.filterInventoryBackups(report.Velero.RecentBackups)
	report.AckRequired = false
	if report.Scope == "" {
		report.Scope = "summary"
	}
	message := protocol.NewMessage(protocol.MessageKindEvent, protocol.MessageAgentInventoryReport, c.cfg.ClusterID, c.cfg.AgentID, report)
	if err := c.writeJSON(message); err != nil {
		return err
	}
	c.logger.Info("inventory sent",
		"cluster_id", c.cfg.ClusterID,
		"full", report.Full,
		"node_count", report.Cluster.NodeCount,
		"application_count", len(report.Apps),
		"inventory_hash", report.InventoryHash,
	)
	return nil
}

func (c *Client) filterInventoryBackups(backups []map[string]any) []map[string]any {
	if len(backups) == 0 {
		return backups
	}
	filtered := make([]map[string]any, 0, len(backups))
	for _, backup := range backups {
		labels := stringMapFromAny(backup["labels"])
		sourceClusterID := strings.TrimSpace(labels["hypercdr.io/source-cluster-id"])
		if sourceClusterID != "" && sourceClusterID != c.cfg.ClusterID {
			continue
		}
		filtered = append(filtered, backup)
	}
	return filtered
}

func (c *Client) sendHeartbeat(_ bool) error {
	c.inventoryMu.RLock()
	snapshot := c.lastInventory
	c.inventoryMu.RUnlock()
	veleroStatus := snapshot.Report.Velero.Status
	if veleroStatus == "" {
		veleroStatus = "unknown"
	}
	c.runtimeObservationMu.RLock()
	observed := c.runtimeObservation
	c.runtimeObservationMu.RUnlock()
	agentImage := observed.agentImage
	if agentImage == "" {
		agentImage = c.cfg.AgentImage
	}
	veleroRuntime := observed.velero
	payload := protocol.HeartbeatPayload{
		NodeCacheUsageSupported:    c.nodeCacheUsageSupported(),
		CacheObservationPending:    c.agentRuntime != nil && veleroRuntime.CacheState == nil,
		CacheState:                 veleroRuntime.CacheState,
		AckRequired:                false,
		Status:                     "healthy",
		AgentVersion:               c.cfg.AgentVersion,
		AgentImage:                 agentImage,
		AgentImageID:               observed.agentImageID,
		AgentImageDigest:           observed.agentDigest,
		VeleroStatus:               veleroStatus,
		VeleroVersion:              veleroRuntime.Version,
		VeleroImage:                veleroRuntime.Image,
		VeleroImageDigest:          veleroRuntime.ImageDigest,
		VeleroServerReady:          veleroRuntime.ServerReady,
		VeleroNodeAgentDesired:     veleroRuntime.NodeAgentDesired,
		VeleroNodeAgentReady:       veleroRuntime.NodeAgentReady,
		VeleroNodeAgentImageDigest: veleroRuntime.NodeAgentImageDigest,
		ActiveTasks:                c.activeTaskCount(),
		LastInventoryAt:            snapshot.Report.CollectedAt.Format(time.RFC3339),
	}
	message := protocol.NewMessage(protocol.MessageKindEvent, protocol.MessageAgentHeartbeat, c.cfg.ClusterID, c.cfg.AgentID, payload)
	if err := c.writeJSON(message); err != nil {
		return err
	}
	c.logger.Info("heartbeat sent",
		"cluster_id", c.cfg.ClusterID,
		"status", payload.Status,
		"last_inventory_at", payload.LastInventoryAt,
	)
	return nil
}

func (c *Client) writeJSON(value any) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.conn.WriteJSON(value)
}

func (c *Client) writeRawJSON(raw []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.conn.WriteMessage(websocket.TextMessage, raw)
}

func (c *Client) sendReliableEvent(value any) error {
	if err := c.outbox.add(value); err != nil {
		return err
	}
	return c.writeJSON(value)
}
