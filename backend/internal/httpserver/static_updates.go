package httpserver

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hypercdr-platform/platform/backend/internal/store"
)

//go:embed update-public-key.pub
var officialUpdatePublicKey []byte

type updateIndex struct {
	SchemaVersion  int    `json:"schemaVersion"`
	Version        string `json:"version"`
	PublishedAt    string `json:"publishedAt"`
	Manifest       string `json:"manifest"`
	ManifestSHA256 string `json:"manifestSha256"`
	ReleaseURL     string `json:"releaseUrl"`
}

// Signed bytes are persisted, not merely their parsed content. Cache loading
// repeats signature and digest checks with the configured trust root.
type verifiedUpdateCache struct {
	Source            string    `json:"source"`
	KeyHash           string    `json:"keyHash"`
	Index             []byte    `json:"index"`
	IndexSignature    []byte    `json:"indexSignature"`
	Manifest          []byte    `json:"manifest,omitempty"`
	ManifestSignature []byte    `json:"manifestSignature,omitempty"`
	CheckedAt         time.Time `json:"checkedAt"`
	LastAttemptAt     time.Time `json:"lastAttemptAt"`
	Warning           string    `json:"warning,omitempty"`
}

func verifyUpdateSignature(body, signature, publicPEM []byte) error {
	block, _ := pem.Decode(publicPEM)
	if block == nil {
		return fmt.Errorf("update verification public key is invalid")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return fmt.Errorf("update verification public key: %w", err)
	}
	public, ok := key.(ed25519.PublicKey)
	if !ok {
		return fmt.Errorf("update verification requires an Ed25519 public key")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(signature)))
	if err != nil || !ed25519.Verify(public, body, sig) {
		return fmt.Errorf("update signature verification failed")
	}
	return nil
}

func (r *Router) updateSource() (string, []byte, error) {
	base := strings.TrimRight(r.cfg.UpdateBaseURL, "/")
	if base == "" {
		if r.cfg.ReleaseRepository == "" {
			return "", nil, fmt.Errorf("update source is not configured")
		}
		channel := "community"
		if r.productInfo.Edition == "enterprise" {
			channel = "enterprise"
		}
		base = "https://raw.githubusercontent.com/" + r.cfg.ReleaseRepository + "/main/updates/" + channel
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", nil, fmt.Errorf("update source URL is invalid")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")) {
		return "", nil, fmt.Errorf("update source must use HTTPS")
	}
	key := officialUpdatePublicKey
	if r.cfg.UpdatePublicKeyFile != "" {
		key, err = os.ReadFile(r.cfg.UpdatePublicKeyFile)
		if err != nil {
			return "", nil, fmt.Errorf("read update verification public key: %w", err)
		}
	}
	return base, key, nil
}

func decodeUpdateIndex(cache *verifiedUpdateCache, key []byte, edition string) (updateIndex, error) {
	var index updateIndex
	if err := verifyUpdateSignature(cache.Index, cache.IndexSignature, key); err != nil {
		return index, err
	}
	if err := json.Unmarshal(cache.Index, &index); err != nil {
		return index, fmt.Errorf("invalid update index: %w", err)
	}
	if index.SchemaVersion != 1 || !editionReleaseVersionPattern.MatchString(index.Version) || !releaseTagMatchesEdition(index.Version, edition) {
		return index, fmt.Errorf("update index version or channel is invalid")
	}
	if _, err := time.Parse(time.RFC3339, index.PublishedAt); err != nil {
		return index, fmt.Errorf("update index publication time is invalid")
	}
	if index.Manifest != "releases/"+index.Version+"/manifest.json" || !validImageDigest("sha256:"+index.ManifestSHA256) {
		return index, fmt.Errorf("update manifest path or digest is invalid")
	}
	return index, nil
}

func decodeUpdateManifest(body []byte, version string) (store.PlatformRelease, error) {
	var release store.PlatformRelease
	if err := json.Unmarshal(body, &release); err != nil {
		return release, fmt.Errorf("invalid release manifest: %w", err)
	}
	if release.Version != version {
		return release, fmt.Errorf("release manifest version does not match %s", version)
	}
	for _, name := range requiredReleaseComponents {
		component := release.ComponentManifest[name]
		if component.Image == "" || component.Version == "" || !validImageDigest(component.ImageDigest) {
			return release, fmt.Errorf("release manifest is missing a complete %s entry", name)
		}
	}
	release.ID, release.Status = version, "published"
	api, frontend := release.ComponentManifest["platform-api"], release.ComponentManifest["platform-frontend"]
	release.APIImage, release.APIImageDigest = api.Image, api.ImageDigest
	release.FrontendImage, release.FrontendImageDigest = frontend.Image, frontend.ImageDigest
	return release, nil
}

func verifiedManifest(cache *verifiedUpdateCache, index updateIndex, key []byte) (store.PlatformRelease, error) {
	if err := verifyUpdateSignature(cache.Manifest, cache.ManifestSignature, key); err != nil {
		return store.PlatformRelease{}, err
	}
	digest := sha256.Sum256(cache.Manifest)
	if hex.EncodeToString(digest[:]) != index.ManifestSHA256 {
		return store.PlatformRelease{}, fmt.Errorf("release manifest SHA256 does not match signed update index")
	}
	release, err := decodeUpdateManifest(cache.Manifest, index.Version)
	release.PublishedAt, _ = time.Parse(time.RFC3339, index.PublishedAt)
	return release, err
}

func readUpdateFile(ctx context.Context, client *http.Client, target string) ([]byte, error) {
	var result []byte
	err := retryReleaseRead(ctx, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "hypercdr-platform")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return &releaseHTTPError{status: resp.StatusCode, operation: "download update file " + target}
		}
		result, err = io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
		if len(result) > 8<<20 {
			return fmt.Errorf("update file exceeds 8 MiB")
		}
		return err
	})
	return result, err
}

func (r *Router) updateCachePath() string {
	if r.cfg.DeployDir == "" {
		return ""
	}
	channel := "community"
	if r.productInfo.Edition == "enterprise" {
		channel = "enterprise"
	}
	return filepath.Join(r.cfg.DeployDir, "updates", channel, "verified-cache.json")
}

func (r *Router) saveUpdateCache(cache *verifiedUpdateCache) error {
	path := r.updateCachePath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if len(cache.Manifest) > 0 {
		var index updateIndex
		if err := json.Unmarshal(cache.Index, &index); err != nil {
			return err
		}
		directory := filepath.Join(filepath.Dir(path), "releases", index.Version)
		if err := os.MkdirAll(directory, 0700); err != nil {
			return err
		}
		for name, body := range map[string][]byte{"manifest.json": cache.Manifest, "manifest.json.sig": cache.ManifestSignature} {
			target := filepath.Join(directory, name)
			if old, err := os.ReadFile(target); err == nil {
				if string(old) != string(body) {
					return fmt.Errorf("cached historical manifest is immutable: %s", index.Version)
				}
				continue
			}
			if err := os.WriteFile(target, body, 0600); err != nil {
				return err
			}
		}
	}
	body, err := json.Marshal(cache)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".verified-cache-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(body); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (r *Router) loadUpdateCache(source string, key []byte) {
	if r.updateCatalogLoaded {
		return
	}
	r.updateCatalogLoaded = true
	var cache verifiedUpdateCache
	body, err := os.ReadFile(r.updateCachePath())
	if err != nil || json.Unmarshal(body, &cache) != nil {
		return
	}
	hash := sha256.Sum256(key)
	if cache.Source != source || cache.KeyHash != hex.EncodeToString(hash[:]) {
		return
	}
	index, err := decodeUpdateIndex(&cache, key, r.productInfo.Edition)
	if err != nil {
		return
	}
	if len(cache.Manifest) > 0 {
		if _, err := verifiedManifest(&cache, index, key); err != nil {
			return
		}
	}
	r.updateCatalog = &cache
}

func (r *Router) fetchStaticUpdate(ctx context.Context, source string, key []byte, previous *verifiedUpdateCache) (*verifiedUpdateCache, error) {
	client := newUpdateClient()
	defer client.CloseIdleConnections()
	cache := &verifiedUpdateCache{Source: source, LastAttemptAt: time.Now().UTC()}
	hash := sha256.Sum256(key)
	cache.KeyHash = hex.EncodeToString(hash[:])
	var err error
	if cache.Index, err = readUpdateFile(ctx, client, source+"/latest.json"); err != nil {
		return nil, err
	}
	if cache.IndexSignature, err = readUpdateFile(ctx, client, source+"/latest.json.sig"); err != nil {
		return nil, err
	}
	index, err := decodeUpdateIndex(cache, key, r.productInfo.Edition)
	if err != nil {
		return nil, err
	}
	if previous != nil && len(previous.Index) > 0 {
		old, oldErr := decodeUpdateIndex(previous, key, r.productInfo.Edition)
		if oldErr == nil {
			if compare, ok := compareNumericVersions(index.Version, old.Version); ok && compare < 0 {
				return nil, fmt.Errorf("update index attempts to downgrade from %s to %s", old.Version, index.Version)
			}
			if old.Version == index.Version && old.ManifestSHA256 != index.ManifestSHA256 {
				return nil, fmt.Errorf("published manifest for %s is immutable", index.Version)
			}
			if old.Version == index.Version && old.ManifestSHA256 == index.ManifestSHA256 && len(previous.Manifest) > 0 {
				cache.Manifest, cache.ManifestSignature = previous.Manifest, previous.ManifestSignature
				if _, err := verifiedManifest(cache, index, key); err == nil {
					cache.CheckedAt = time.Now().UTC()
					return cache, nil
				}
			}
		}
	}
	cache.CheckedAt = time.Now().UTC()
	if cache.Manifest, err = readUpdateFile(ctx, client, source+"/"+index.Manifest); err == nil {
		cache.ManifestSignature, err = readUpdateFile(ctx, client, source+"/"+index.Manifest+".sig")
	}
	if err == nil {
		_, err = verifiedManifest(cache, index, key)
	}
	if err != nil {
		cache.Manifest, cache.ManifestSignature = nil, nil
		cache.Warning = fmt.Sprintf("Version %s is published, but its component manifest could not be verified: %v", index.Version, err)
	}
	return cache, nil
}

func (r *Router) updateResponse(cache *verifiedUpdateCache, key []byte, cached bool) availableReleaseResponse {
	response := availableReleaseResponse{Items: []store.PlatformRelease{}, Cached: cached}
	if body, err := os.ReadFile(r.cfg.ReleaseManifestPath); err == nil {
		var installed store.PlatformRelease
		if json.Unmarshal(body, &installed) == nil {
			if release, err := decodeUpdateManifest(body, installed.Version); err == nil {
				response.InstalledRelease = &release
			}
		}
	}
	if cache == nil {
		return response
	}
	if !cache.CheckedAt.IsZero() {
		response.CheckedAt = cache.CheckedAt.UTC().Format(time.RFC3339)
	}
	response.LastAttemptAt = cache.LastAttemptAt.UTC().Format(time.RFC3339)
	next := cache.LastAttemptAt.Add(time.Hour)
	if cache.Warning != "" {
		next = cache.LastAttemptAt.Add(time.Minute)
	}
	response.NextCheckAt = next.Format(time.RFC3339)
	response.Warning, response.Stale = cache.Warning, cache.Warning != ""
	index, err := decodeUpdateIndex(cache, key, r.productInfo.Edition)
	if err != nil {
		return response
	}
	if link, err := url.Parse(index.ReleaseURL); err == nil && link.Scheme == "https" && link.Host != "" {
		response.ReleaseURL = index.ReleaseURL
	}
	release, err := verifiedManifest(cache, index, key)
	if err != nil {
		release = store.PlatformRelease{ID: index.Version, Version: index.Version, Status: "published"}
		response.ManifestErrors = map[string]string{index.Version: cache.Warning}
	}
	response.Items = append(response.Items, release)
	return response
}

func (r *Router) listStaticUpdates(w http.ResponseWriter, req *http.Request) {
	source, key, err := r.updateSource()
	if err != nil {
		writeJSON(w, 502, map[string]any{"error": "update_source_invalid", "message": err.Error()})
		return
	}
	r.releaseCatalogMu.Lock()
	r.loadUpdateCache(source, key)
	cache := r.updateCatalog
	force := req.URL.Query().Get("refresh") == "true"
	due := cache == nil || time.Since(cache.LastAttemptAt) >= time.Hour || (cache.Warning != "" && time.Since(cache.LastAttemptAt) >= time.Minute) || (force && time.Since(cache.LastAttemptAt) >= time.Minute)
	if cache != nil && !due {
		response := r.updateResponse(cache, key, true)
		response.Checking = r.updateCatalogFlight != nil
		r.releaseCatalogMu.Unlock()
		writeJSON(w, 200, response)
		return
	}
	if flight := r.updateCatalogFlight; flight != nil {
		if cache != nil && len(cache.Index) > 0 && !force {
			response := r.updateResponse(cache, key, true)
			response.Checking = true
			r.releaseCatalogMu.Unlock()
			writeJSON(w, 200, response)
			return
		}
		r.releaseCatalogMu.Unlock()
		select {
		case <-flight:
			r.listStaticUpdates(w, req)
		case <-req.Context().Done():
		}
		return
	}
	flight := make(chan struct{})
	r.updateCatalogFlight = flight
	if cache != nil && len(cache.Index) > 0 && !force {
		response := r.updateResponse(cache, key, true)
		response.Checking = true
		r.releaseCatalogMu.Unlock()
		if !r.startWorker(func() { r.performStaticUpdate(source, key, cache, flight) }) {
			r.releaseCatalogMu.Lock()
			r.updateCatalogFlight = nil
			close(flight)
			r.releaseCatalogMu.Unlock()
			response.Checking = false
		}
		writeJSON(w, 200, response)
		return
	}
	r.releaseCatalogMu.Unlock()
	response := r.performStaticUpdate(source, key, cache, flight)
	writeJSON(w, 200, response)
}

func (r *Router) performStaticUpdate(source string, key []byte, cache *verifiedUpdateCache, flight chan struct{}) availableReleaseResponse {
	// The shared check survives an individual browser closing or timing out.
	ctx, cancel := context.WithTimeout(r.backgroundContext(), 40*time.Second)
	next, fetchErr := r.fetchStaticUpdate(ctx, source, key, cache)
	cancel()
	if fetchErr != nil {
		if cache == nil {
			next = &verifiedUpdateCache{Source: source}
		} else {
			value := *cache
			next = &value
		}
		next.LastAttemptAt, next.Warning = time.Now().UTC(), "Could not check the official update source: "+fetchErr.Error()
	}
	if err := r.saveUpdateCache(next); err != nil {
		next.Warning = strings.TrimSpace(next.Warning + " Update cache could not be saved: " + err.Error())
	}
	r.releaseCatalogMu.Lock()
	r.updateCatalog = next
	r.updateCatalogFlight = nil
	response := r.updateResponse(next, key, false)
	close(flight)
	r.releaseCatalogMu.Unlock()
	return response
}

type discardUpdateResponse struct{ header http.Header }

func (w *discardUpdateResponse) Header() http.Header            { return w.header }
func (w *discardUpdateResponse) WriteHeader(int)                {}
func (w *discardUpdateResponse) Write(body []byte) (int, error) { return len(body), nil }

func (r *Router) scheduleUpdateChecks() {
	// Test-only routers and short-lived handlers have no worker lifecycle.
	if r.workerContext == nil {
		return
	}
	r.updateCatalogOnce.Do(func() {
		r.startWorker(func() {
			// Spread installations over a five-minute window, then check hourly.
			for r.waitForBackgroundDelay(time.Hour + time.Duration(time.Now().UnixNano()%300)*time.Second) {
				req, _ := http.NewRequestWithContext(r.backgroundContext(), http.MethodGet, "http://localhost/api/v1/platform/available-releases", nil)
				r.listStaticUpdates(&discardUpdateResponse{header: make(http.Header)}, req)
			}
		})
	})
}

func releaseTagMatchesEdition(tag, edition string) bool {
	enterprise := strings.HasPrefix(tag, "ee-v") || strings.Contains(tag, "-ent.")
	if edition == "enterprise" {
		return enterprise
	}
	return !enterprise && (strings.HasPrefix(tag, "ce-v") || strings.HasPrefix(tag, "v"))
}
