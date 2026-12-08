package store

import "strings"
import "time"
import "regexp"

func normalizeDiagnosticLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return "debug"
	case "warn", "warning":
		return "warning"
	case "error", "fatal":
		return "error"
	default:
		return "info"
	}
}

func redactDiagnosticDetails(value map[string]any) map[string]any {
	result := map[string]any{}
	for key, item := range value {
		normalized := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "_", ""), "-", ""))
		if isDiagnosticSecretKey(normalized) {
			result[key] = "[REDACTED]"
			continue
		}
		switch nested := item.(type) {
		case map[string]any:
			result[key] = redactDiagnosticDetails(nested)
		case []any:
			result[key] = redactDiagnosticArray(nested)
		case string:
			result[key] = redactDiagnosticText(nested)
		default:
			result[key] = item
		}
	}
	return result
}

func isDiagnosticSecretKey(key string) bool {
	for _, marker := range []string{"password", "token", "authorization", "secret", "credential", "accesskey", "serviceaccountkey"} {
		if strings.Contains(key, marker) {
			return true
		}
	}
	return false
}

func diagnosticLogFromInput(input DiagnosticLogInput, now time.Time) DiagnosticLog {
	scope := input.Scope
	if scope != "system" {
		scope = "tenant"
	}
	eventAt := input.EventAt
	if eventAt.IsZero() {
		eventAt = now
	}
	return DiagnosticLog{ID: newID(), TenantID: input.TenantID, Scope: scope, Level: normalizeDiagnosticLevel(input.Level), Component: strings.TrimSpace(input.Component), Operation: strings.TrimSpace(input.Operation), Message: redactDiagnosticText(strings.TrimSpace(input.Message)), ClusterID: input.ClusterID, TaskID: input.TaskID, CommandID: input.CommandID, RequestID: input.RequestID, ErrorCode: input.ErrorCode, Status: input.Status, DurationMS: input.DurationMS, Details: redactDiagnosticDetails(input.Details), EventAt: eventAt.UTC(), CreatedAt: now, Fingerprint: strings.TrimSpace(input.Fingerprint)}
}

func diagnosticLogMatches(item DiagnosticLog, f DiagnosticLogFilter) bool {
	clusterComponent := item.Component == "comm-agent" || item.Component == "velero" || item.Component == "node-agent"
	if (f.Source == "platform" && clusterComponent) || (f.Source == "cluster" && !clusterComponent) {
		return false
	}
	if f.Scope != "" && item.Scope != f.Scope || f.TenantID != "" && item.TenantID != f.TenantID || f.Level != "" && item.Level != f.Level || f.Component != "" && item.Component != f.Component || f.ClusterID != "" && item.ClusterID != f.ClusterID || f.TaskID != "" && item.TaskID != f.TaskID {
		return false
	}
	if !f.From.IsZero() && item.EventAt.Before(f.From) || !f.To.IsZero() && item.EventAt.After(f.To) {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(f.Query))
	return q == "" || strings.Contains(strings.ToLower(item.Message+" "+item.Operation+" "+item.ErrorCode+" "+item.TaskID+" "+item.RequestID), q)
}

func paginateDiagnosticLogs(items []DiagnosticLog, f DiagnosticLogFilter) []DiagnosticLog {
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	if offset >= len(items) {
		return []DiagnosticLog{}
	}
	limit := f.Limit
	if limit <= 0 || limit > 5000 {
		limit = 200
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	return items[offset:end]
}

func redactDiagnosticArray(values []any) []any {
	result := make([]any, len(values))
	for i, v := range values {
		switch x := v.(type) {
		case map[string]any:
			result[i] = redactDiagnosticDetails(x)
		case []any:
			result[i] = redactDiagnosticArray(x)
		case string:
			result[i] = redactDiagnosticText(x)
		default:
			result[i] = v
		}
	}
	return result
}

var diagnosticSecretAssignment = regexp.MustCompile(`(?i)(password|passwd|token|secret(?:key)?|access[_-]?key|authorization|credential)\s*[:=]\s*[^\s,;]+`)
var diagnosticBearer = regexp.MustCompile(`(?i)Bearer\s+[a-z0-9._~+/-]+=*`)

var diagnosticJSONSecret = regexp.MustCompile(`(?i)("[^"\n]*(?:password|passwd|token|secret|access[_-]?key|credential|authorization|kubeconfig)[^"\n]*"\s*:\s*)"(?:\\.|[^"\\])*"`)

func redactDiagnosticText(s string) string {
	s = diagnosticJSONSecret.ReplaceAllString(s, `${1}"[REDACTED]"`)

	return diagnosticBearer.ReplaceAllString(diagnosticSecretAssignment.ReplaceAllString(s, "$1=[REDACTED]"), "Bearer [REDACTED]")
}
