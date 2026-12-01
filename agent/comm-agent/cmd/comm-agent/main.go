package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"hypercdr-platform/agent/comm-agent/internal/cacheusage"
	"hypercdr-platform/agent/comm-agent/internal/config"
	"hypercdr-platform/agent/comm-agent/internal/executor"
	"hypercdr-platform/agent/comm-agent/internal/inventory"
	"hypercdr-platform/agent/comm-agent/internal/kube"
	"hypercdr-platform/agent/comm-agent/internal/wsclient"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "storage-validation-probe" {
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "storage probe requires mode and directory")
			os.Exit(1)
		}
		if err := kube.RunStorageValidationProbe(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "consistency-recovery-manifest" {
		fmt.Fprintln(os.Stderr, "application coordination components are no longer supported; use CSI snapshots")
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "consistency-recover" {
		fmt.Fprintln(os.Stderr, "application coordination components are no longer supported; use CSI snapshots")
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "cache-usage" {
		if err := cacheusage.Run(context.Background(), os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	cfg := config.Load()
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level:       cfg.LogLevel,
		ReplaceAttr: utcLogTime,
	}))

	logger.Info("comm-agent starting",
		"endpoint", cfg.PlatformEndpoint,
		"namespace", cfg.Namespace,
		"backup_backend", cfg.BackupBackend,
	)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := validateClusterBackupBackend(cfg.ClusterType, cfg.BackupBackend); err != nil {
		logger.Error("invalid cluster backup backend", "error", err)
		os.Exit(1)
	}
	if cfg.PlatformPreflightOnly {
		endpoint, err := wsclient.CheckPlatformConnectivity(cfg)
		if err != nil {
			logger.Error("platform connectivity preflight failed", "error", err)
			os.Exit(1)
		}
		logger.Info("platform connectivity preflight passed", "endpoint", endpoint)
		return
	}

	var applier kube.ManifestApplier
	var uninstaller kube.Uninstaller
	var handoverManager kube.ControlPlaneHandoverManager
	if strings.EqualFold(cfg.ExecutorMode, executor.ModeKubernetes) {
		dynamicApplier, err := kube.NewDynamicManifestApplier(cfg.KubeconfigPath)
		if err != nil {
			logger.Error("failed to initialize kubernetes manifest applier", "error", err)
			os.Exit(1)
		}
		applier = dynamicApplier
		logger.Info("kubernetes manifest applier initialized")
		kubeUninstaller, err := kube.NewKubernetesUninstaller(cfg.KubeconfigPath)
		if err != nil {
			logger.Error("failed to initialize kubernetes uninstaller", "error", err)
			os.Exit(1)
		}
		uninstaller = kubeUninstaller
		handover, err := kube.NewKubernetesControlPlaneHandoverManager(cfg.KubeconfigPath)
		if err != nil {
			logger.Error("failed to initialize control-plane handover manager", "error", err)
			os.Exit(1)
		}
		handoverManager = handover
		rolledBack, err := handoverManager.RollbackExpired(ctx, cfg.Namespace, time.Now().UTC())
		if err != nil {
			// A short Kubernetes API outage must not put the agent into a
			// CrashLoop. The deadline watcher below retries this reconciliation.
			logger.Warn("failed to reconcile pending control-plane handover; continuing and retrying in background", "error", err)
		}
		if rolledBack {
			logger.Warn("expired control-plane handover was rolled back; waiting for deployment restart")
			return
		}
	}

	go wsclient.RunSnapshotCleanup(ctx, cfg, logger, applier)

	var collector inventory.Collector
	if strings.EqualFold(cfg.InventoryMode, "kubernetes") {
		reader, err := kube.NewKubernetesClusterReader(cfg.KubeconfigPath, cfg.Namespace)
		if err != nil {
			logger.Error("failed to initialize kubernetes inventory reader", "error", err)
			os.Exit(1)
		}
		if strings.TrimSpace(cfg.ClusterName) == "" || cfg.ClusterName == "unknown-cluster" || cfg.ClusterName == "unnamed cluster" {
			detectCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			var identity kube.ControlPlaneIdentity
			var detectErr error
			if strings.EqualFold(cfg.ClusterType, "huaweicloud-cce") {
				if cceName, err := reader.DetectCCEClusterName(detectCtx); err == nil {
					identity.Name = cceName
				} else {
					detectErr = err
				}
			}
			if identity.Name == "" {
				identity, detectErr = reader.DetectControlPlaneIdentity(detectCtx)
			}
			cancel()
			if detectErr != nil {
				logger.Warn("failed to detect default cluster name", "error", detectErr)
			} else {
				cfg.ClusterName = identity.Name
				cfg.ControlPlaneIP = identity.InternalIP
				logger.Info("detected default cluster name", "name", identity.Name, "control_plane_ip", identity.InternalIP)
			}
		}
		collector = inventory.NewKubernetesCollector(cfg, reader)
		logger.Info("kubernetes inventory collector initialized")
	}

	var credentialStore kube.CredentialStore
	if cfg.CredentialSecretEnabled {
		store, err := kube.NewSecretCredentialStore(cfg.KubeconfigPath, cfg.Namespace, cfg.CredentialSecretName)
		if err != nil {
			logger.Error("failed to initialize credential secret store", "error", err)
			os.Exit(1)
		}
		credentialStore = store
		for {
			saved, ok, err := credentialStore.Load(ctx)
			if err != nil {
				logger.Warn("failed to load agent credential from secret; retrying", "error", err)
				if !waitForRetry(ctx, logger) {
					return
				}
				continue
			}
			if ok {
				cfg.ClusterID = saved.ClusterID
				cfg.AgentCredential = saved.Credential
				cfg.InstallToken = ""
				logger.Info("loaded agent credential from secret", "cluster_id", cfg.ClusterID)
			}
			break
		}
	}

	if handoverManager != nil {
		go watchHandoverDeadline(ctx, logger, handoverManager, cfg.Namespace)
	}

	var persistCancel context.CancelFunc
	var persistMu sync.Mutex
	defer func() {
		if persistCancel != nil {
			persistCancel()
		}
	}()
	for {
		client := wsclient.NewWithRuntimeDependencies(cfg, logger, applier, collector, uninstaller)
		accepted, err := client.Register()
		if err != nil {
			logger.Error("registration failed; retrying", "error", err)
			if !waitForRetry(ctx, logger) {
				return
			}
			continue
		}

		logger.Info("registration accepted",
			"tenant_id", accepted.TenantID,
			"cluster_id", accepted.ClusterID,
			"cluster_name", accepted.ClusterName,
			"heartbeat_interval_seconds", accepted.HeartbeatIntervalSeconds,
			"inventory_resync_interval_seconds", accepted.InventoryResyncIntervalSeconds,
		)
		cfg.ClusterID = accepted.ClusterID
		cfg.AgentCredential = accepted.AgentCredential
		cfg.InstallToken = ""
		if credentialStore != nil {
			// Credential persistence is retried independently of task observation.
			// Cancel the previous writer before replacing its credential snapshot.
			if persistCancel != nil {
				persistCancel()
			}
			persistCtx, cancel := context.WithCancel(ctx)
			persistCancel = cancel
			go func(credential kube.AgentCredential) {
				persistMu.Lock()
				defer persistMu.Unlock()
				persistCredentialWithRetry(persistCtx, logger, credentialStore, credential, time.Second)
			}(kube.AgentCredential{
				ClusterID: accepted.ClusterID, Credential: accepted.AgentCredential,
			})
		}

		if err := client.RunHeartbeat(); err != nil {
			logger.Error("heartbeat loop failed; reconnecting", "error", err)
			if !waitForRetry(ctx, logger) {
				return
			}
			continue
		}
		return
	}
}

func validateClusterBackupBackend(clusterType, backupBackend string) error {
	isOpenShift := strings.EqualFold(strings.TrimSpace(clusterType), "openshift")
	isOADP := strings.EqualFold(strings.TrimSpace(backupBackend), "oadp")
	if isOADP && !isOpenShift {
		return fmt.Errorf("oadp backend requires an OpenShift cluster type")
	}
	if isOpenShift && !isOADP {
		return fmt.Errorf("OpenShift cluster type requires the oadp backend")
	}
	return nil
}

func watchHandoverDeadline(ctx context.Context, logger *slog.Logger, manager kube.ControlPlaneHandoverManager, namespace string) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			rolledBack, err := manager.RollbackExpired(ctx, namespace, now.UTC())
			if err != nil {
				logger.Error("failed to enforce control-plane handover deadline", "error", err)
				continue
			}
			if rolledBack {
				logger.Warn("control-plane handover deadline expired; rollback initiated")
				return
			}
		}
	}
}

func utcLogTime(_ []string, attr slog.Attr) slog.Attr {
	if attr.Key == slog.TimeKey {
		attr.Value = slog.TimeValue(attr.Value.Time().UTC())
	}
	return attr
}

func waitForRetry(ctx context.Context, logger *slog.Logger) bool {
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		logger.Info("stop signal received")
		return false
	case <-timer.C:
		return true
	}
}

func persistCredentialWithRetry(ctx context.Context, logger *slog.Logger, store kube.CredentialStore, credential kube.AgentCredential, delay time.Duration) {
	for ctx.Err() == nil {
		attemptCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := store.Save(attemptCtx, credential)
		cancel()
		if err == nil {
			logger.Info("agent credential persisted")
			return
		}
		logger.Warn("credential persistence unavailable; agent continues with accepted credential and retries", "error", err)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(delay*2, 30*time.Second)
	}
}
