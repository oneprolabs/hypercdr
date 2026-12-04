package httpserver

import (
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"hypercdr-platform/platform/backend/internal/config"
)

func TestInstallerEndpointDefaults(t *testing.T) {
	for _, test := range []struct {
		name           string
		address        string
		forwardedHost  string
		forwardedProto string
		want           string
	}{
		{"domain", "https://app.hypercdr.com/install.sh", "", "", "wss://app.hypercdr.com/ws/agent"},
		{"ip", "https://192.168.8.149:12443/install.sh", "", "", "wss://192.168.8.149:12443/ws/agent"},
		{"http", "http://platform:18080/install.sh", "", "", "ws://platform:18080/ws/agent"},
		{"proxy", "http://api:18080/install.sh", "app.hypercdr.com", "https", "wss://app.hypercdr.com/ws/agent"},
		{"proxy-ip", "http://api:18080/install.sh", "192.168.8.149:12443", "https", "wss://192.168.8.149:12443/ws/agent"},
		{"ipv6", "https://[2001:db8::1]:12443/install.sh", "", "", "wss://[2001:db8::1]:12443/ws/agent"},
	} {
		t.Run(test.name, func(t *testing.T) {
			router := &Router{cfg: config.Config{PublicBaseURL: "https://old-platform:9443", AgentPrivateWSEndpoint: "wss://private/ws/agent", AgentWSEndpoint: "wss://configured/ws/agent", AgentPublicWSEndpoint: "wss://public/ws/agent"}}
			req := httptest.NewRequest("GET", test.address, nil)
			req.Header.Set("X-Forwarded-Host", test.forwardedHost)
			req.Header.Set("X-Forwarded-Proto", test.forwardedProto)
			if got := router.installerAgentWSEndpoint(req); got != test.want {
				t.Fatalf("endpoint = %q, want %q", got, test.want)
			}
		})
	}
}

func TestInstallerArgumentsOverrideEmbeddedDefaults(t *testing.T) {
	prefix, _, found := strings.Cut(installScriptTemplate, `if [[ -z "$TOKEN" ]]; then`)
	if !found {
		t.Fatal("installer argument validation boundary missing")
	}
	prefix = strings.ReplaceAll(prefix, "{{INSTALLER_PROVIDER_MODULES}}", "")
	prefix = strings.ReplaceAll(prefix, "{{AGENT_WS_ENDPOINT}}", "wss://embedded/ws/agent")
	for _, placeholder := range []string{"TOKEN_VALIDATE_URL", "AGENT_UNINSTALL_URL", "VELERO_CRDS_URL", "REGISTRY_CA_URL", "PLATFORM_CA_URL"} {
		prefix = strings.ReplaceAll(prefix, "{{"+placeholder+"}}", "https://embedded/resource")
	}
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"defaults", nil, "wss://embedded/ws/agent|false"},
		{"override", []string{"--platform-ip", "192.168.8.149", "--install-registry-ca", "true"}, "wss://192.168.8.149/ws/agent|true"},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string{"-s", "--"}, test.args...)
			command := exec.Command("bash", args...)
			command.Stdin = strings.NewReader(prefix + "\nprintf '%s|%s' \"$ENDPOINT\" \"$INSTALL_REGISTRY_CA\"\n")
			output, err := command.CombinedOutput()
			if err != nil || string(output) != test.want {
				t.Fatalf("arguments produced %q, error %v; want %q", output, err, test.want)
			}
		})
	}
}
