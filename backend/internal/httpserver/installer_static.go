package httpserver

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// The configured public address is the authority for the static artifact. Proxy
// headers and the address used to download it never alter installation defaults.
func (r *Router) installerBaseURL() (string, error) {
	base := strings.TrimSpace(r.cfg.PublicBaseURL)
	if base == "" {
		base = strings.TrimSpace(r.cfg.BaseURL)
	}
	if r.store != nil {
		settings, found, err := r.store.GetPlatformSettings()
		if err != nil {
			return "", fmt.Errorf("read platform address: %w", err)
		}
		if found && strings.TrimSpace(settings.PublicEndpoint) != "" {
			base = strings.TrimSpace(settings.PublicEndpoint)
		}
	}
	base = strings.TrimRight(base, "/")
	u, err := url.Parse(base)
	if err != nil || u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(base, "\"'`$\\\r\n\t #") {
		return "", fmt.Errorf("configure a valid external platform address with its port using HCDR_PUBLIC_BASE_URL or platform public endpoint settings")
	}
	return base, nil
}

func (r *Router) installScript(w http.ResponseWriter, req *http.Request) {
	r.installerFileMu.Lock()
	defer r.installerFileMu.Unlock()
	if r.installerFile == "" {
		base, err := r.installerBaseURL()
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "installer_address_unavailable", "message": err.Error()})
			return
		}
		script, err := r.renderInstallScript(req.Context(), base)
		if err == nil {
			var file *os.File
			file, err = os.CreateTemp("", "hypercdr-install-*.sh")
			if err == nil {
				_, err = file.WriteString(script)
				closeErr := file.Close()
				if err == nil {
					err = closeErr
				}
				if err == nil {
					r.installerFile = file.Name()
				} else {
					_ = os.Remove(file.Name())
				}
			}
		}
		if err != nil {
			r.logger.Error("failed to generate static installer", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "installer_unavailable", "message": "Static installer is not available; retry after checking platform configuration and active release."})
			return
		}
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, req, r.installerFile)
}
