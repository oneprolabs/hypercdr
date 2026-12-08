package httpserver

import (
	"hypercdr-platform/platform/backend/internal/store"
	"reflect"
)

type auditListResponse struct {
	Items   []store.AuditLog `json:"items"`
	HasMore bool             `json:"hasMore"`
	Limit   int              `json:"limit"`
	Offset  int              `json:"offset"`
}

func applyAuditPayloadContract(pattern string, operation map[string]any) bool {
	if pattern == "GET /api/v1/audit-logs/export" {
		operation["x-hypercdr-payload-contract"] = true
		responses := operation["responses"].(map[string]any)
		delete(responses, "2XX")
		responses["200"] = map[string]any{"description": "CSV export of the complete authorized filtered history; UTC or requested IANA timezone.", "content": map[string]any{"text/csv": map[string]any{"schema": map[string]any{"type": "string"}}}}
		return true
	}
	if pattern != "GET /api/v1/audit-logs" {
		return false
	}
	applyPayloadShape(operation, payloadContract{Response: reflect.TypeFor[auditListResponse]()}, 200)
	operation["description"] = "Authorized audit records; organization, category, search and time filters precede pagination. System administrators can explicitly select an organization or platform-management scope. Registration-token events are excluded."
	operation["parameters"] = append(operation["parameters"].([]any),
		map[string]any{"name": "limit", "in": "query", "schema": map[string]any{"type": "integer", "default": 50}, "description": "1 to 500; other values use 50."},
		map[string]any{"name": "offset", "in": "query", "schema": map[string]any{"type": "integer", "default": 0}, "description": "Negative values use zero."})
	return true
}
