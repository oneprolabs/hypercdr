package httpserver

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hypercdr-platform/platform/backend/internal/config"
)

type staticUpdateFixture struct {
	mu        sync.Mutex
	files     map[string][]byte
	calls     atomic.Int32
	fail      atomic.Bool
	server    *httptest.Server
	key       ed25519.PrivateKey
	public    []byte
	directory string
	gate      chan struct{}
}

func newStaticUpdateFixture(t *testing.T) *staticUpdateFixture {
	t.Helper()
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(public)
	f := &staticUpdateFixture{files: map[string][]byte{}, key: private, public: pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), directory: t.TempDir()}
	f.setVersion("ce-v0.0.75")
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if f.fail.Load() {
			w.WriteHeader(404)
			return
		}
		f.mu.Lock()
		gate := f.gate
		body, ok := f.files[r.URL.Path]
		f.mu.Unlock()
		if gate != nil && r.URL.Path == "/latest.json" {
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		if !ok {
			t.Errorf("unexpected runtime API/file request: %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(f.server.Close)
	if err := os.WriteFile(filepath.Join(f.directory, "public.pem"), f.public, 0600); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *staticUpdateFixture) sign(body []byte) []byte {
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(f.key, body)) + "\n")
}
func (f *staticUpdateFixture) setVersion(version string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	manifest, _ := json.Marshal(catalogTestManifest(version))
	digest := sha256.Sum256(manifest)
	path := "releases/" + version + "/manifest.json"
	index, _ := json.Marshal(updateIndex{SchemaVersion: 1, Version: version, PublishedAt: "2026-12-07T00:00:00Z", Manifest: path, ManifestSHA256: hex.EncodeToString(digest[:])})
	f.files["/latest.json"], f.files["/latest.json.sig"] = index, f.sign(index)
	f.files["/"+path], f.files["/"+path+".sig"] = manifest, f.sign(manifest)
}
func (f *staticUpdateFixture) router() *Router {
	return &Router{cfg: config.Config{ReleaseRepository: "oneprolabs/hypercdr", UpdateBaseURL: f.server.URL, UpdatePublicKeyFile: filepath.Join(f.directory, "public.pem"), DeployDir: filepath.Join(f.directory, "deploy")}}
}
func queryStaticUpdate(t *testing.T, r *Router, force bool) availableReleaseResponse {
	t.Helper()
	path := "/api/v1/platform/available-releases"
	if force {
		path += "?refresh=true"
	}
	w := httptest.NewRecorder()
	r.listAvailableReleases(w, httptest.NewRequest("GET", path, nil))
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var response availableReleaseResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response
}

func TestStaticUpdatesSignedFilesCacheRestartAndReuse(t *testing.T) {
	f := newStaticUpdateFixture(t)
	r := f.router()
	first := queryStaticUpdate(t, r, false)
	if len(first.Items) != 1 || first.Items[0].Version != "ce-v0.0.75" || first.Warning != "" || f.calls.Load() != 4 {
		t.Fatalf("response=%+v calls=%d", first, f.calls.Load())
	}
	queryStaticUpdate(t, r, true)
	if f.calls.Load() != 4 {
		t.Fatal("refresh cooldown did not suppress duplicate downloads")
	}
	r.updateCatalog.LastAttemptAt = time.Now().Add(-2 * time.Minute)
	queryStaticUpdate(t, r, true)
	if f.calls.Load() != 6 {
		t.Fatal("unchanged manifest should not be downloaded again")
	}
	restarted := f.router()
	response := queryStaticUpdate(t, restarted, false)
	if !response.Cached || response.Items[0].Version != "ce-v0.0.75" || f.calls.Load() != 6 {
		t.Fatal("verified persistent cache was not reused")
	}
	if _, err := os.Stat(filepath.Join(r.cfg.DeployDir, "updates/community/releases/ce-v0.0.75/manifest.json")); err != nil {
		t.Fatal(err)
	}
}

func TestStaticUpdatesFailurePreservesKnownVersionAndRetry(t *testing.T) {
	f := newStaticUpdateFixture(t)
	r := f.router()
	queryStaticUpdate(t, r, false)
	f.fail.Store(true)
	r.updateCatalog.LastAttemptAt = time.Now().Add(-2 * time.Minute)
	response := queryStaticUpdate(t, r, true)
	if !response.Stale || !strings.Contains(response.Warning, "HTTP 404") || response.Items[0].Version != "ce-v0.0.75" {
		t.Fatalf("lost known information: %+v", response)
	}
	calls := f.calls.Load()
	queryStaticUpdate(t, r, true)
	if f.calls.Load() != calls {
		t.Fatal("failure retry was not throttled")
	}
	f.fail.Store(false)
	f.setVersion("ce-v0.0.76")
	r.updateCatalog.LastAttemptAt = time.Now().Add(-2 * time.Minute)
	response = queryStaticUpdate(t, r, true)
	if response.Stale || response.Warning != "" || response.Items[0].Version != "ce-v0.0.76" {
		t.Fatalf("retry did not recover: %+v", response)
	}
	if _, err := os.Stat(filepath.Join(r.cfg.DeployDir, "updates/community/releases/ce-v0.0.75/manifest.json")); err != nil {
		t.Fatal("historical cache lost", err)
	}
}

func TestStaticUpdatesRejectTamperingDowngradeAndManifestMutation(t *testing.T) {
	for _, scenario := range []string{"index_signature", "manifest_signature", "digest", "downgrade", "immutable"} {
		t.Run(scenario, func(t *testing.T) {
			f := newStaticUpdateFixture(t)
			r := f.router()
			queryStaticUpdate(t, r, false)
			f.setVersion("ce-v0.0.76")
			f.mu.Lock()
			switch scenario {
			case "index_signature":
				f.files["/latest.json"] = append(f.files["/latest.json"], byte(' '))
			case "manifest_signature":
				f.files["/releases/ce-v0.0.76/manifest.json"] = append(f.files["/releases/ce-v0.0.76/manifest.json"], byte(' '))
			case "digest":
				f.files["/releases/ce-v0.0.76/manifest.json"] = append(f.files["/releases/ce-v0.0.76/manifest.json"], byte(' '))
				f.files["/releases/ce-v0.0.76/manifest.json.sig"] = f.sign(f.files["/releases/ce-v0.0.76/manifest.json"])
			case "immutable":
				var index updateIndex
				json.Unmarshal(f.files["/latest.json"], &index)
				index.Version = "ce-v0.0.75"
				index.Manifest = "releases/ce-v0.0.75/manifest.json"
				index.ManifestSHA256 = strings.Repeat("b", 64)
				f.files["/latest.json"], _ = json.Marshal(index)
				f.files["/latest.json.sig"] = f.sign(f.files["/latest.json"])
			}
			f.mu.Unlock()
			if scenario == "downgrade" {
				f.setVersion("ce-v0.0.74")
			}
			r.updateCatalog.LastAttemptAt = time.Now().Add(-2 * time.Minute)
			response := queryStaticUpdate(t, r, true)
			if response.Warning == "" {
				t.Fatal("untrusted or stale change was accepted")
			}
			for _, release := range response.Items {
				if len(release.ComponentManifest) > 0 && release.Version != "ce-v0.0.75" {
					t.Fatal("unverified manifest exposed as usable")
				}
			}
		})
	}
}

func TestStaticUpdatesConcurrentChecksShareOneDownload(t *testing.T) {
	f := newStaticUpdateFixture(t)
	r := f.router()
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() { defer wg.Done(); queryStaticUpdate(t, r, true) }()
	}
	wg.Wait()
	if f.calls.Load() != 4 {
		t.Fatalf("expected one four-file check, got %d", f.calls.Load())
	}
}

func TestStaticUpdatesRejectTamperedDiskCache(t *testing.T) {
	f := newStaticUpdateFixture(t)
	r := f.router()
	queryStaticUpdate(t, r, false)
	var cache verifiedUpdateCache
	body, _ := os.ReadFile(r.updateCachePath())
	json.Unmarshal(body, &cache)
	cache.Manifest = append(cache.Manifest, byte(' '))
	body, _ = json.Marshal(cache)
	os.WriteFile(r.updateCachePath(), body, 0600)
	f.fail.Store(true)
	response := queryStaticUpdate(t, f.router(), false)
	if len(response.Items) != 0 || response.Warning == "" {
		t.Fatal("tampered disk cache was trusted")
	}
}

func TestStaticUpdatesExpiredCacheIsImmediateWhileOneBackgroundCheckRuns(t *testing.T) {
	f := newStaticUpdateFixture(t)
	r := f.router()
	queryStaticUpdate(t, r, false)
	f.setVersion("ce-v0.0.76")
	gate := make(chan struct{})
	f.mu.Lock()
	f.gate = gate
	f.mu.Unlock()
	defer func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	}()
	r.updateCatalog.LastAttemptAt = time.Now().Add(-2 * time.Hour)
	start := time.Now()
	response := queryStaticUpdate(t, r, false)
	if time.Since(start) > time.Second || !response.Checking || response.Items[0].Version != "ce-v0.0.75" {
		t.Fatal("expired cache was not served immediately")
	}
	second := queryStaticUpdate(t, r, false)
	if !second.Checking || second.Items[0].Version != "ce-v0.0.75" {
		t.Fatal("concurrent reader lost cached state")
	}
	close(gate)
	response = queryStaticUpdate(t, r, true)
	if response.Checking || response.Items[0].Version != "ce-v0.0.76" || f.calls.Load() != 8 {
		t.Fatalf("background result=%+v calls=%d", response, f.calls.Load())
	}
}
