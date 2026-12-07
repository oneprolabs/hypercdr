package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"hypercdr-platform/platform/backend/internal/store"
)

type githubRelease struct {
	ID          int64         `json:"id"`
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	Body        string        `json:"body"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	PublishedAt string        `json:"published_at"`
	Assets      []githubAsset `json:"assets"`
	AssetsURL   string        `json:"assets_url"`
}
type githubAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	APIURL string `json:"url"`
}

func readReleaseJSON(ctx context.Context, client *http.Client, url string, target any) error {
	return retryReleaseRead(ctx, func() error {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		request.Header.Set("Accept", "application/json, application/octet-stream")
		if strings.Contains(url, "/releases/assets/") {
			request.Header.Set("Accept", "application/octet-stream")
		}
		request.Header.Set("User-Agent", "hypercdr-platform")
		response, err := client.Do(request)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return &releaseHTTPError{status: response.StatusCode, operation: "read release metadata"}
		}
		var body json.RawMessage
		if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&body); err != nil {
			return err
		}
		return json.Unmarshal(body, target)
	})
}

func loadReleaseEntry(ctx context.Context, client *http.Client, item githubRelease) (store.PlatformRelease, error) {
	version := strings.TrimPrefix(item.TagName, "v")
	publishedAt, _ := time.Parse(time.RFC3339, item.PublishedAt)
	entry := store.PlatformRelease{ID: item.TagName, Version: version, ReleaseNotes: item.Body, Status: "published", PublishedAt: publishedAt}
	assets := item.Assets
	if len(assets) == 0 && item.AssetsURL != "" {
		if err := readReleaseJSON(ctx, client, item.AssetsURL, &assets); err != nil {
			return entry, err
		}
	}
	for _, asset := range assets {
		if asset.Name != "release-manifest.json" {
			continue
		}
		var manifest struct {
			Version               string                            `json:"version"`
			DatabaseSchemaVersion string                            `json:"databaseSchemaVersion"`
			RollbackSupported     bool                              `json:"rollbackSupported"`
			ComponentManifest     map[string]store.ReleaseComponent `json:"componentManifest"`
		}
		downloadURL := asset.APIURL
		if downloadURL == "" {
			downloadURL = asset.URL
		}
		err := readReleaseJSON(ctx, client, downloadURL, &manifest)
		// GitHub's official asset API avoids an extra github.com hop. Some
		// installations return asset metadata instead of the attachment; retain
		// the published browser URL as a fallback within the same deadline.
		if (err != nil || manifest.Version == "") && asset.APIURL != "" && asset.URL != "" && ctx.Err() == nil {
			err = readReleaseJSON(ctx, client, asset.URL, &manifest)
		}
		if err != nil {
			return entry, err
		}
		if manifest.Version != version {
			return entry, fmt.Errorf("release manifest version does not match %s", version)
		}
		for _, name := range requiredReleaseComponents {
			component := manifest.ComponentManifest[name]
			if component.Image == "" || component.Version == "" || !validImageDigest(component.ImageDigest) {
				return entry, fmt.Errorf("release manifest is missing a complete %s entry", name)
			}
		}
		entry.ComponentManifest = manifest.ComponentManifest
		entry.DatabaseSchemaVersion = manifest.DatabaseSchemaVersion
		entry.RollbackSupported = manifest.RollbackSupported
		entry.APIImage, entry.APIImageDigest = manifest.ComponentManifest["platform-api"].Image, manifest.ComponentManifest["platform-api"].ImageDigest
		entry.FrontendImage, entry.FrontendImageDigest = manifest.ComponentManifest["platform-frontend"].Image, manifest.ComponentManifest["platform-frontend"].ImageDigest
		return entry, nil
	}
	return entry, fmt.Errorf("release-manifest.json is not available for %s", version)
}

// Four workers share the request deadline, so historical timeouts do not add
// up serially. Every entry retains its identity even if its manifest fails.
func loadReleaseEntries(ctx context.Context, client *http.Client, releases []githubRelease, edition string) ([]store.PlatformRelease, map[string]string) {
	eligible := make([]githubRelease, 0, len(releases))
	for _, release := range releases {
		if !release.Draft && !release.Prerelease && releaseTagMatchesEdition(release.TagName, edition) {
			eligible = append(eligible, release)
		}
	}
	items := make([]store.PlatformRelease, len(eligible))
	failures := make([]error, len(eligible))
	jobs := make(chan int, len(eligible))
	for i := range eligible {
		jobs <- i
	}
	close(jobs)
	var workers sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range jobs {
				release := eligible[i]
				if ctx.Err() != nil {
					items[i] = store.PlatformRelease{ID: release.TagName, Version: strings.TrimPrefix(release.TagName, "v"), Status: "published"}
					failures[i] = ctx.Err()
					continue
				}
				items[i], failures[i] = loadReleaseEntry(ctx, client, release)
			}
		}()
	}
	workers.Wait()
	manifestErrors := map[string]string{}
	for i, err := range failures {
		if err != nil {
			manifestErrors[items[i].Version] = err.Error()
		}
	}
	return items, manifestErrors
}

func (r *Router) listAvailableReleases(w http.ResponseWriter, req *http.Request) {
	ctx, cancel := context.WithTimeout(req.Context(), 25*time.Second)
	defer cancel()
	if strings.TrimSpace(r.cfg.ReleaseRepository) == "" {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "release_repository_not_configured"})
		return
	}
	r.releaseCatalogMu.Lock()
	ttl := 5 * time.Minute
	if len(r.releaseCatalogErrors) > 0 {
		ttl = 30 * time.Second
	}
	if req.URL.Query().Get("refresh") != "true" && time.Since(r.releaseCatalogAt) < ttl && r.releaseCatalogItems != nil {
		response := availableReleaseResponse{Items: nonNilSlice(append([]store.PlatformRelease(nil), r.releaseCatalogItems...)), Cached: true, ManifestErrors: r.releaseCatalogErrors}
		r.releaseCatalogMu.Unlock()
		writeJSON(w, http.StatusOK, response)
		return
	}
	if time.Since(r.releaseCatalogFailure) < 5*time.Second {
		r.releaseCatalogMu.Unlock()
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "release_catalog_backoff", "message": "Release catalog is temporarily unavailable. Retry in a few seconds."})
		return
	}
	r.releaseCatalogMu.Unlock()
	client := &http.Client{Timeout: 15 * time.Second}
	url := "https://api.github.com/repos/" + strings.TrimSpace(r.cfg.ReleaseRepository) + "/releases?per_page=30"
	var releases []githubRelease
	if err := readReleaseJSON(ctx, client, url, &releases); err != nil {
		r.releaseCatalogMu.Lock()
		r.releaseCatalogFailure = time.Now()
		r.releaseCatalogMu.Unlock()
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "release_catalog_unavailable", "message": fmt.Sprintf("Could not load release metadata: %v. Check GitHub connectivity and retry.", err)})
		return
	}
	items, manifestErrors := loadReleaseEntries(ctx, client, releases, r.productInfo.Edition)
	if req.Context().Err() != nil {
		return
	}
	r.releaseCatalogMu.Lock()
	r.releaseCatalogItems = append([]store.PlatformRelease{}, items...)
	r.releaseCatalogErrors = manifestErrors
	r.releaseCatalogAt = time.Now()
	r.releaseCatalogFailure = time.Time{}
	r.releaseCatalogMu.Unlock()
	writeJSON(w, http.StatusOK, availableReleaseResponse{Items: nonNilSlice(items), Cached: false, ManifestErrors: manifestErrors})
}

func releaseTagMatchesEdition(tag, edition string) bool {
	enterprise := strings.HasPrefix(tag, "ee-v") || strings.Contains(tag, "-ent.")
	if edition == "enterprise" {
		return enterprise
	}
	return !enterprise && (strings.HasPrefix(tag, "ce-v") || strings.HasPrefix(tag, "v"))
}
