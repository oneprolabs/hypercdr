package httpserver

import "reflect"

func applyOperationsPayloadContract(pattern string, operation map[string]any) bool {
	switch pattern {
	case "GET /api/v1/operations/health":
		applyPayloadShape(operation, payloadContract{Response: reflect.TypeFor[healthResponse]()}, 200)
	case "GET /api/v1/operations/tenants":
		applyPayloadShape(operation, payloadContract{Response: reflect.TypeFor[listResponse[operationTenant]]()}, 200)
	default:
		return false
	}
	operation["description"] = "Operations-only explicitly selected scope; cross-organization access requires system administration and is audited. Business APIs retain their ownership rules."
	return true
}

type operationTenant struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
