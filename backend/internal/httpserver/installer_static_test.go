package httpserver

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"hypercdr-platform/platform/backend/internal/config"
	"hypercdr-platform/platform/backend/internal/store"
)

func TestStaticInstallerIgnoresDownloadHeaders(t *testing.T) {
	repo := newTestStore(t)
	components := map[string]store.ReleaseComponent{}
	for _, name := range []string{"comm-agent", "velero", "velero-plugin-for-aws", "velero-plugin-for-microsoft-azure", "velero-plugin-for-gcp"} {
		components[name] = store.ReleaseComponent{Version: "test", Image: "registry.example/" + name + ":test", ImageDigest: "sha256:" + strings.Repeat("a", 64)}
	}
	if _, err := repo.UpsertPlatformRelease(store.PlatformReleaseInput{Version: "test", APIImage: "registry.example/api:test", FrontendImage: "registry.example/frontend:test", Status: "active", ComponentManifest: components}); err != nil {
		t.Fatal(err)
	}
	r := &Router{cfg: config.Config{PublicBaseURL: "https://192.168.9.159:12443", AgentNamespace: "hypercdr-agent"}, store: repo, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	t.Cleanup(func() {
		if r.installerFile != "" {
			_ = os.Remove(r.installerFile)
		}
	})
	var first, path string
	for _, address := range []string{"http://internal:8080/install.sh", "https://other.example:9999/install.sh"} {
		req := httptest.NewRequest("GET", address, nil)
		req.Header.Set("X-Forwarded-Host", "wrong.example")
		req.Header.Set("X-Forwarded-Proto", "http")
		w := httptest.NewRecorder()
		r.installScript(w, req)
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		body := w.Body.String()
		for _, want := range []string{`ENDPOINT="wss://192.168.9.159:12443/ws/agent"`, "https://192.168.9.159:12443/api/v1/agent-tokens/validate", "https://192.168.9.159:12443" + veleroCRDsPath} {
			if !strings.Contains(body, want) {
				t.Fatalf("missing %s", want)
			}
		}
		if first != "" && (body != first || r.installerFile != path) {
			t.Fatal("request regenerated static artifact")
		}
		first, path = body, r.installerFile
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != first {
		t.Fatalf("static file mismatch: %v", err)
	}
	cmd := exec.CommandContext(context.Background(), "bash", "-n", path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bash syntax: %v %s", err, output)
	}
}

func TestStaticInstallerRejectsMissingOrUnsafeAddress(t *testing.T) {
	for _, base := range []string{"", "platform:12443", "ftp://platform", "https://user:pass@platform", "https://platform/path", "https://platform?query=1", "https://platform/\"$(id)"} {
		t.Run(base, func(t *testing.T) {
			r := &Router{cfg: config.Config{PublicBaseURL: base}}
			w := httptest.NewRecorder()
			req := httptest.NewRequest("GET", "https://valid.example/install.sh", nil)
			req.Header.Set("X-Forwarded-Host", "valid.example")
			r.installScript(w, req)
			if w.Code != 503 || r.installerFile != "" {
				t.Fatalf("invalid address accepted: %d", w.Code)
			}
		})
	}
}
