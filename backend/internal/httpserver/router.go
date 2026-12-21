package httpserver

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"hypercdr-platform/platform/backend/internal/config"
	"hypercdr-platform/platform/backend/internal/protocol"
	"hypercdr-platform/platform/backend/internal/store"
)

type Router struct {
	installerFileMu        sync.Mutex
	installerFile          string
	cacheSettingsMu        sync.Mutex
	workerContext          context.Context
	stopWorkers            context.CancelFunc
	workers                sync.WaitGroup
	workerMu               sync.Mutex
	workersClosing         bool
	cfg                    config.Config
	logger                 *slog.Logger
	mux                    *http.ServeMux
	routeContracts         []RouteContract
	store                  store.Store
	hub                    *sessionHub
	inventoryMu            sync.Mutex
	snapshotPlanMu         sync.Mutex
	inventory              map[string]inventoryRequestStatus
	imageDigestMu          sync.Mutex
	imageDigests           map[string]imageDigestCacheEntry
	releaseCatalogMu       sync.Mutex
	updateCatalog          *verifiedUpdateCache
	updateCatalogLoaded    bool
	updateCatalogFlight    chan struct{}
	updateCatalogOnce      sync.Once
	logRequestMu           sync.Mutex
	logRequests            map[string]chan protocol.LogReportPayload
	backupContentRequestMu sync.Mutex
	backupContentRequests  map[string]chan protocol.BackupContentReportPayload
	contentIndexMu         sync.Mutex
	contentIndexing        map[string]struct{}
	contentIndexSlots      chan struct{}
	taskDispatchMu         sync.Mutex
	recoveryDispatching    sync.Map // task ID to in-process storage preflight and dispatch owner
	unregisterMu           sync.Mutex
	unregisterCleaning     map[string]struct{}
	logCollectMu           sync.Mutex
	logMaintMu             sync.Mutex
	logMaintRun            bool
	logCleanupAt           time.Time
	cceRegistrationMu      sync.Mutex
	registrationRequestMu  sync.Mutex
	cceRegistrationUploads map[string]cceKubeconfigUpload
	diagnosticLogRetention time.Duration
	extensionRoutes        []ExtensionRoute
	logRetryAfter          map[string]time.Time
	schedulerOnce          sync.Once
	productInfo            ProductInfo
	productInfoProvider    func() ProductInfo
	scopedLicenseProvider  func(context.Context, EditionPrincipal) (any, error)
	editionAuthorizer      EditionAuthorizer
	editionAdmission       EditionAdmissionController
	editionMetering        EditionMeteringObserver
	identityProvider       EditionIdentityProvider
	auditSink              EditionAuditSink
}

type ProductInfo struct {
	Product      string `json:"product"`
	Edition      string `json:"edition"`
	Capabilities any    `json:"capabilities"`
	License      any    `json:"license"`
}

type EditionPrincipal struct {
	Username, ID, TenantID, Email, Role string
	SystemAdmin                         bool
}

type EditionAuthorizationRequest struct {
	Method    string
	Path      string
	Principal EditionPrincipal
}

type EditionAuthorizationDecision struct {
	Allowed bool
	Code    string
	Message string
}

type EditionAuthorizer func(context.Context, EditionAuthorizationRequest) EditionAuthorizationDecision
type EditionAdmissionRequest struct {
	Operation   string
	TenantID    string
	ClusterID   string
	WorkerNodes int
	Required    EditionLicenseUsageDelta
	ReleaseDate time.Time
}
type EditionLicenseUsageDelta struct {
	WorkerNodes int
	Clusters    int
	Tenants     int
}
type EditionAdmissionController func(context.Context, EditionAdmissionRequest) EditionAuthorizationDecision
type EditionMeteredNode struct {
	Name     string
	Billable bool
}
type EditionMeteringEvent struct {
	Operation string
	TenantID  string
	ClusterID string
	Nodes     []EditionMeteredNode
}
type EditionMeteringObserver func(context.Context, EditionMeteringEvent) error
type EditionAgentTaskDispatcher func(context.Context, string, string, string, time.Time) error

type RouterOption func(*Router)

func WithEditionAdmissionController(controller EditionAdmissionController) RouterOption {
	return func(router *Router) { router.editionAdmission = controller }
}

func WithEditionMeteringObserver(observer EditionMeteringObserver) RouterOption {
	return func(router *Router) { router.editionMetering = observer }
}

type ExtensionRoute struct {
	Public  bool
	Pattern string
	Handler func(http.ResponseWriter, *http.Request, EditionPrincipal)
}

type EditionIdentity struct {
	ID                 string     `json:"id"`
	TenantID           string     `json:"tenantId"`
	TenantName         string     `json:"tenantName"`
	Username           string     `json:"username"`
	EmailVerifiedAt    *time.Time `json:"emailVerifiedAt,omitempty"`
	Email              string     `json:"email"`
	DisplayName        string     `json:"displayName,omitempty"`
	Role               string     `json:"role"`
	RoleID             string     `json:"roleId,omitempty"`
	RoleName           string     `json:"roleName,omitempty"`
	Permissions        []string   `json:"permissions,omitempty"`
	Status             string     `json:"status"`
	AuthProvider       string     `json:"authProvider"`
	TimeZone           string     `json:"timeZone,omitempty"`
	Theme              string     `json:"theme,omitempty"`
	SystemAdmin        bool       `json:"systemAdmin,omitempty"`
	MustChangePassword bool       `json:"mustChangePassword"`
}

type EditionIdentitySession struct {
	Token     string
	ExpiresAt time.Time
}

type EditionIdentityProfileUpdate struct{ ID, Email, DisplayName, TimeZone string }

type EditionIdentityProvider interface {
	Authenticate(context.Context, string, string) (EditionIdentity, bool, error)
	CreateSession(context.Context, string, time.Duration) (EditionIdentitySession, error)
	AuthenticateSession(context.Context, string) (EditionIdentity, bool, error)
	DeleteSession(context.Context, string) error
	UpdateProfile(context.Context, EditionIdentityProfileUpdate) (EditionIdentity, bool, error)
	SetPassword(context.Context, string, string, bool) (EditionIdentity, bool, error)
	CreatePasswordResetToken(context.Context, string, time.Duration) (string, bool, error)
	ResetPassword(context.Context, string, string) (bool, error)
}

type EditionAuditEvent struct {
	TenantID, ActorID, Actor, Action, ResourceType, ResourceID, ResourceName, Result, Message string
	HTTPStatus                                                                                int
}
type EditionAuditSink interface {
	RecordAudit(context.Context, EditionAuditEvent) error
}

func WithDiagnosticLogRetention(retention time.Duration) RouterOption {
	return func(router *Router) {
		if retention > 0 {
			router.diagnosticLogRetention = retention
		}
	}
}

func WithExtensionRoutes(routes []ExtensionRoute) RouterOption {
	return func(router *Router) {
		router.extensionRoutes = append([]ExtensionRoute(nil), routes...)
	}
}

func WithIdentityProvider(provider EditionIdentityProvider) RouterOption {
	return func(router *Router) { router.identityProvider = provider }
}

func WithAuditSink(sink EditionAuditSink) RouterOption {
	return func(router *Router) { router.auditSink = sink }
}

func WithEditionRuntimeBinder(binder func(EditionAgentTaskDispatcher)) RouterOption {
	return func(router *Router) {
		if binder != nil {
			binder(router.dispatchControlPlaneHandover)
		}
	}
}

type requestUserContextKey struct{}
type requestIDContextKey struct{}

const (
	agentPongWait   = 90 * time.Second
	agentPingPeriod = 30 * time.Second
	imageDigestTTL  = 10 * time.Minute
	veleroCRDsPath  = "/assets/velero/v1.18.2/crds.yaml"
)

var cleanObjectStoragePrefix = deleteObjectStoragePrefix

func (r *Router) getProductInfo(w http.ResponseWriter, req *http.Request) {
	current := r.productInfo
	if r.productInfoProvider != nil {
		current = r.productInfoProvider()
	}
	if r.scopedLicenseProvider != nil {
		actor, authenticated := requestUser(req)
		if !authenticated {
			current.License = map[string]string{"mode": "runtime", "status": "unknown", "detail": "Sign in to view license information"}
			writeJSON(w, http.StatusOK, current)
			return
		}
		license, err := r.scopedLicenseProvider(req.Context(), EditionPrincipal{Username: actor.Username, ID: actor.ID, TenantID: actor.TenantID, Email: actor.Email, Role: actor.Role, SystemAdmin: actor.SystemAdmin})
		if err != nil {
			writeJSON(w, 503, map[string]any{"error": "license_status_unavailable"})
			return
		}
		current.License = license
	}
	writeJSON(w, http.StatusOK, current)
}
func WithScopedLicenseStatusProvider(provider func(context.Context, EditionPrincipal) (any, error)) RouterOption {
	return func(router *Router) { router.scopedLicenseProvider = provider }
}

func WithProductInfoProvider(provider func() ProductInfo) RouterOption {
	return func(router *Router) { router.productInfoProvider = provider }
}

type inventoryRequestStatus struct {
	RequestID     string                     `json:"requestId"`
	MessageID     string                     `json:"messageId,omitempty"`
	ClusterID     string                     `json:"clusterId"`
	Scope         string                     `json:"scope"`
	Namespace     string                     `json:"namespace,omitempty"`
	Status        string                     `json:"status"`
	ErrorCode     string                     `json:"errorCode,omitempty"`
	Message       string                     `json:"message,omitempty"`
	CreatedAt     time.Time                  `json:"createdAt"`
	CompletedAt   time.Time                  `json:"completedAt,omitempty"`
	SnapshotCheck *snapshotPrerequisiteCheck `json:"snapshotCheck,omitempty"`
}

type imageDigestCacheEntry struct {
	Digest    string
	ExpiresAt time.Time
}

func NewRouter(cfg config.Config, logger *slog.Logger, repo store.Store) http.Handler {
	return NewRouterWithProductInfo(cfg, logger, repo, ProductInfo{Product: "HyperCDR", Edition: "community", Capabilities: map[string]any{}}, nil)
}

func NewRouterWithProductInfo(cfg config.Config, logger *slog.Logger, repo store.Store, productInfo ProductInfo, args ...any) http.Handler {
	workerContext, stopWorkers := context.WithCancel(context.Background())
	var editionAuthorizer EditionAuthorizer
	router := &Router{
		workerContext: workerContext, stopWorkers: stopWorkers,
		cfg:                    cfg,
		logger:                 logger,
		mux:                    http.NewServeMux(),
		store:                  repo,
		hub:                    newSessionHub(),
		inventory:              map[string]inventoryRequestStatus{},
		imageDigests:           map[string]imageDigestCacheEntry{},
		logRequests:            map[string]chan protocol.LogReportPayload{},
		backupContentRequests:  map[string]chan protocol.BackupContentReportPayload{},
		contentIndexing:        map[string]struct{}{},
		contentIndexSlots:      make(chan struct{}, 2),
		logRetryAfter:          map[string]time.Time{},
		cceRegistrationUploads: map[string]cceKubeconfigUpload{},
		productInfo:            productInfo,
		diagnosticLogRetention: 30 * 24 * time.Hour,
	}
	for _, arg := range args {
		switch value := arg.(type) {
		case EditionAuthorizer:
			editionAuthorizer = value
		case RouterOption:
			value(router)
		}
	}
	if router.identityProvider == nil {
		router.identityProvider = storeIdentityProvider{store: repo}
	}
	if router.auditSink == nil {
		router.auditSink = storeAuditSink{store: repo}
	}
	router.editionAuthorizer = editionAuthorizer
	router.routes()
	router.mountExtensionRoutes()
	router.startCCEKubeconfigJanitor()
	router.startScheduler()
	return &managedRouter{Handler: router.withPlatformAuth(router.withAccessLog(router.withAuditLog(router.mux))), router: router}
}

func (r *Router) mountExtensionRoutes() {
	for _, route := range r.extensionRoutes {
		route := route
		if strings.TrimSpace(route.Pattern) == "" || route.Handler == nil {
			panic("invalid edition extension route")
		}
		scope := "edition-policy"
		if route.Public {
			parts := strings.Split(route.Pattern, " ")
			webhook := route.Pattern == "POST /api/v1/saas/subscription/webhook"
			contact := route.Pattern == "POST /api/v1/saas/contact"
			if len(parts) != 2 || (parts[0] != "GET" && parts[0] != "POST") || !(webhook || contact || strings.HasPrefix(parts[1], "/api/v1/enterprise/auth/") || strings.HasPrefix(parts[1], "/api/v1/saas/auth/")) || strings.ContainsAny(parts[1], "{}?*\t\r\n") {
				panic("public edition routes must be exact GET/POST identity auth endpoints")
			}
			scope = "public"
		}
		r.routeContracts = append(r.routeContracts, RouteContract{Pattern: route.Pattern, Scope: scope})
		r.mux.HandleFunc(route.Pattern, func(w http.ResponseWriter, req *http.Request) {
			if route.Public {
				route.Handler(w, req, EditionPrincipal{})
				return
			}
			user, ok := requestUser(req)
			if !ok {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "authentication_required"})
				return
			}
			route.Handler(w, req, EditionPrincipal{Username: user.Username, ID: user.ID, TenantID: user.TenantID, Email: user.Email, Role: user.Role, SystemAdmin: user.SystemAdmin})
		})
	}
}

func validReleaseToken(expected, provided string) bool {
	expected = strings.TrimSpace(expected)
	provided = strings.TrimSpace(provided)
	if expected == "" || provided == "" || len(expected) != len(provided) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) == 1
}

func requiresAdmin(req *http.Request) bool {
	p := req.URL.Path
	if strings.HasPrefix(p, "/api/v1/clusters/") && strings.HasSuffix(p, "/sync-settings") && req.Method != http.MethodGet {
		return true
	}
	if strings.HasPrefix(p, "/api/v1/clusters/") && strings.Contains(p, "/cache-settings") && req.Method != http.MethodGet {
		return true
	}
	if strings.HasPrefix(p, "/api/v1/users") {
		return true
	}
	if req.Method != http.MethodGet && (strings.HasPrefix(p, "/api/v1/platform/releases") || strings.HasPrefix(p, "/api/v1/platform/upgrades")) {
		return true
	}
	return (strings.Contains(p, "/agent/upgrade") || strings.Contains(p, "/velero/upgrade")) && req.Method == http.MethodPost
}

func requiresSystemAdmin(req *http.Request) bool {
	p := req.URL.Path
	if p == "/api/v1/community-migrations" || p == "/api/v1/community-migrations/authorizations" {
		return true
	}

	if strings.HasPrefix(p, "/api/v1/tenants") {
		return true
	}
	if strings.HasPrefix(p, "/api/v1/email-settings") {
		return true
	}
	return strings.HasPrefix(p, "/api/v1/platform/releases") || strings.HasPrefix(p, "/api/v1/platform/upgrades")
}

type backupTaskRequest struct {
	ClusterID               string                  `json:"clusterId"`
	AppID                   string                  `json:"appId"`
	ProtectionPlanID        string                  `json:"protectionPlanId"`
	SourceNamespace         string                  `json:"sourceNamespace"`
	SourceNamespaces        []string                `json:"sourceNamespaces"`
	Scope                   string                  `json:"scope"`
	IncludedResources       []string                `json:"includedResources"`
	LabelSelector           store.LabelSelector     `json:"labelSelector"`
	StorageRepo             string                  `json:"storageRepo"`
	ExcludedResources       []string                `json:"excludedResources"`
	ResourceSelection       store.ResourceSelection `json:"resourceSelection"`
	IncludeClusterResources bool                    `json:"includeClusterResources"`
	Trigger                 string                  `json:"trigger"`
	RequestedBy             string                  `json:"-"`
}

func requestActor(req *http.Request) string {
	if user, ok := requestUser(req); ok {
		if user.Username != "" {
			return user.Username
		}
		if user.Email != "" {
			return user.Email
		}
		return user.ID
	}
	return "System"
}

func tenantVisible(req *http.Request, tenantID string) bool {
	user, ok := requestUser(req)
	return !ok || tenantID == user.TenantID
}

func (r *Router) clusterVisible(req *http.Request, clusterID string) bool {
	clusters, err := r.store.ListClusters()
	if err != nil {
		return false
	}
	for _, cluster := range clusters {
		if cluster.ID == clusterID {
			return tenantVisible(req, cluster.TenantID)
		}
	}
	return false
}

func (r *Router) tenantGuard(kind string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		_, ok := requestUser(req)
		if !ok {
			next(w, req)
			return
		}
		id := req.PathValue("id")
		allowed := false
		switch kind {
		case "cluster", "cluster-log":
			items, _ := r.store.ListClusters()
			for _, item := range items {
				if item.ID == id && tenantVisible(req, item.TenantID) {
					allowed = true
					break
				}
			}
		case "storage":
			item, found, _ := r.store.GetStorageRepository(id)
			allowed = found && tenantVisible(req, item.TenantID)
		case "policy":
			items, _ := r.store.ListPolicies()
			for _, item := range items {
				if item.ID == id && tenantVisible(req, item.TenantID) {
					allowed = true
					break
				}
			}
		case "tag":
			items, _ := r.store.ListTags()
			for _, item := range items {
				if item.ID == id && tenantVisible(req, item.TenantID) {
					allowed = true
					break
				}
			}
		case "plan":
			item, found, _ := r.store.GetProtectionPlan(id)
			allowed = found && tenantVisible(req, item.TenantID)
		case "application":
			app, found, _ := r.store.GetApplication(id)
			if found {
				clusters, _ := r.store.ListClusters()
				for _, cluster := range clusters {
					if cluster.ID == app.ClusterID && tenantVisible(req, cluster.TenantID) {
						allowed = true
						break
					}
				}
			}
		case "task":
			items, _ := r.store.ListTasks("")
			for _, item := range items {
				if item.ID == id && tenantVisible(req, item.TenantID) {
					allowed = true
					break
				}
			}
		}
		if !allowed {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "resource_not_found"})
			return
		}
		next(w, req)
	}
}

func (r *Router) updateCommunityAdmin(w http.ResponseWriter, req *http.Request) {
	actor, ok := requestUser(req)
	if !ok || !actor.SystemAdmin || actor.ID != req.PathValue("id") {
		writeJSON(w, 404, map[string]any{"error": "user_not_found"})
		return
	}
	var body communityAdminProfileRequest
	if decodeJSON(req, &body) != nil {
		writeJSON(w, 400, map[string]any{"error": "invalid_json"})
		return
	}
	item, found, err := r.store.UpdateUser(store.UserUpdateInput{ID: actor.ID, TenantID: actor.TenantID, Email: actor.Email, DisplayName: body.DisplayName, Role: "admin", Status: "active", TimeZone: actor.TimeZone})
	if err != nil || !found {
		writeJSON(w, 500, map[string]any{"error": "update_user_failed"})
		return
	}
	item.Role = "System Administrator"
	writeJSON(w, 200, item)
}

func (r *Router) resetCommunityAdminPassword(w http.ResponseWriter, req *http.Request) {
	actor, ok := requestUser(req)
	if !ok || !actor.SystemAdmin || actor.ID != req.PathValue("id") {
		writeJSON(w, 404, map[string]any{"error": "user_not_found"})
		return
	}
	var body communityAdminPasswordRequest
	if decodeJSON(req, &body) != nil || !validUserPassword(body.Password) {
		writeJSON(w, 400, map[string]any{"error": "password_invalid"})
		return
	}
	_, found, err := r.store.SetUserPassword(actor.ID, body.Password, false)
	if err != nil || !found {
		writeJSON(w, 500, map[string]any{"error": "password_update_failed"})
		return
	}
	writeJSON(w, 200, communityAdminPasswordResponse{Updated: true})
}

// managedRouter gives the process owner an explicit lifecycle for background
// workers without changing the public constructor's http.Handler interface.
type managedRouter struct {
	http.Handler
	router *Router
}

func (h *managedRouter) Close(ctx context.Context) error {
	h.router.installerFileMu.Lock()
	if h.router.installerFile != "" {
		_ = os.Remove(h.router.installerFile)
	}
	h.router.installerFileMu.Unlock()
	h.router.workerMu.Lock()
	h.router.workersClosing = true
	h.router.stopWorkers()
	h.router.workerMu.Unlock()
	done := make(chan struct{})
	go func() { h.router.workers.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// startWorker serializes admission with shutdown so Wait cannot race an Add
// after the last worker exits. Persisted queued tasks remain available to the
// next process when admission is refused.
func (r *Router) startWorker(run func()) bool {
	if !r.admitWorker() {
		return false
	}
	go func() { defer r.workers.Done(); run() }()
	return true
}

// Hijacked agent connections are not drained by http.Server.Shutdown. They
// use the same admission gate and remain counted until their handler exits.
func (r *Router) admitWorker() bool {
	r.workerMu.Lock()
	if r.workersClosing {
		r.workerMu.Unlock()
		return false
	}
	r.workers.Add(1)
	r.workerMu.Unlock()
	return true
}

func (r *Router) backgroundContext() context.Context {
	if r.workerContext != nil {
		return r.workerContext
	}
	return context.Background()
}

func (r *Router) waitForBackgroundDelay(delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-r.workerDone():
		return false
	case <-timer.C:
		return true
	}
}

func (r *Router) workerDone() <-chan struct{} {
	if r.workerContext == nil {
		return nil
	}
	return r.workerContext.Done()
}
