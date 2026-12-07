package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hypercdr-platform/platform/backend/internal/store"
)

func TestReleaseReadRetriesTransientFailuresButNotPermanentErrors(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusNotFound, http.StatusUnauthorized} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) < 3 {
					w.WriteHeader(status)
					return
				}
				fmt.Fprint(w, `{"ok":true}`)
			}))
			defer server.Close()
			var result map[string]bool
			body, err := readUpdateFile(context.Background(), server.Client(), server.URL)
			if err == nil {
				err = json.Unmarshal(body, &result)
			}
			if status == 503 || status == 429 {
				if err != nil || calls.Load() != 3 || !result["ok"] {
					t.Fatalf("retry: calls=%d result=%v err=%v", calls.Load(), result, err)
				}
			} else if err == nil || calls.Load() != 1 {
				t.Fatalf("permanent error retried: calls=%d err=%v", calls.Load(), err)
			}
		})
	}
}

func TestRegistryDigestRecoversAfterTransientManifestFailure(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
		w.Header().Set("Docker-Content-Digest", "sha256:"+strings.Repeat("a", 64))
	}))
	defer server.Close()
	router := &Router{}
	image := strings.TrimPrefix(server.URL, "https://") + "/repo/image:test"
	digest, err := router.resolveImageDigest(context.Background(), image)
	if err != nil || digest != "sha256:"+strings.Repeat("a", 64) || calls.Load() != 2 {
		t.Fatalf("digest=%s calls=%d err=%v", digest, calls.Load(), err)
	}
	_, err = router.resolveImageDigest(context.Background(), image)
	if err != nil || calls.Load() != 2 {
		t.Fatal("successful immutable digest was not cached")
	}
}

func TestRegistryTokenServiceCanRecoverWithoutSkippingAuthentication(t *testing.T) {
	var tokens atomic.Int32
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			if tokens.Add(1) == 1 {
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, `{"token":"test-only-token"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-only-token" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+server.URL+`/token",service="test",scope="repository:repo/image:pull"`)
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
		w.Header().Set("Docker-Content-Digest", "sha256:"+strings.Repeat("a", 64))
	}))
	defer server.Close()
	_, err := (&Router{}).resolveImageDigest(context.Background(), strings.TrimPrefix(server.URL, "https://")+"/repo/image:test")
	if err != nil || tokens.Load() != 2 {
		t.Fatalf("auth recovery: tokens=%d err=%v", tokens.Load(), err)
	}
}

func TestReleaseImportStillRejectsDigestMismatch(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
		w.Header().Set("Docker-Content-Digest", "sha256:"+strings.Repeat("b", 64))
	}))
	defer server.Close()
	components := map[string]store.ReleaseComponent{}
	for _, name := range requiredReleaseComponents {
		components[name] = store.ReleaseComponent{Version: "test", Image: strings.TrimPrefix(server.URL, "https://") + "/repo/image:test", ImageDigest: "sha256:" + strings.Repeat("a", 64)}
	}
	body, _ := json.Marshal(map[string]any{"version": "ce-v0.0.73", "componentManifest": components})
	response := httptest.NewRecorder()
	(&Router{}).createPlatformRelease(response, httptest.NewRequest("POST", "/", strings.NewReader(string(body))))
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "release_component_digest_changed") {
		t.Fatalf("mismatch bypassed: %d %s", response.Code, response.Body.String())
	}
}

func TestRegistryDigestRetriesTimedOutReadsAndHonorsCancellation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
		w.Header().Set("Docker-Content-Digest", "sha256:success")
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 20 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := retryReleaseRead(ctx, func() error { _, err := resolveRegistryManifestDigest(ctx, client, server.URL, "repo"); return err })
	if err != nil || calls.Load() != 2 {
		t.Fatalf("timeout recovery: calls=%d err=%v", calls.Load(), err)
	}
	cancel()
	before := calls.Load()
	err = retryReleaseRead(ctx, func() error { calls.Add(1); return nil })
	if err == nil || before != calls.Load() {
		t.Fatal("canceled operation made another attempt")
	}
}

func catalogTestManifest(version string) map[string]any {
	components := map[string]store.ReleaseComponent{}
	for _, name := range requiredReleaseComponents {
		components[name] = store.ReleaseComponent{Version: version, Image: "registry.test/" + name + ":" + version, ImageDigest: "sha256:" + strings.Repeat("a", 64)}
	}
	return map[string]any{"version": version, "componentManifest": components}
}
