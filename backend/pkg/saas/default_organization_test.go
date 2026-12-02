package saas

import (
	"context"
	"encoding/json"
	"testing"

	"hypercdr-platform/platform/backend/internal/store"
	"hypercdr-platform/platform/backend/internal/testdb"
)

func TestFreshSystemOrganizationProtection(t *testing.T) {
	service, closeService, err := Open(context.Background(), testdb.New(t), Config{SaaS: true, Origin: "https://platform.test"})
	if err != nil {
		t.Fatal(err)
	}
	defer closeService()
	principal := systemPrincipal(t, service)
	if principal.TenantID == store.DefaultTenantID {
		t.Fatal("fresh SaaS installation reused the historical organization ID")
	}
	response := call(t, service, "GET", "/api/v1/saas/admin/organizations", nil, principal)
	expect(t, response, 200)
	var directory struct {
		Items []struct {
			ID            string
			SystemDefault bool
		}
	}
	if err := json.Unmarshal(response.Body.Bytes(), &directory); err != nil || len(directory.Items) != 1 || directory.Items[0].ID != principal.TenantID || !directory.Items[0].SystemDefault {
		t.Fatalf("random default organization not identified: %s %v", response.Body.String(), err)
	}
	response = call(t, service, "PATCH", "/api/v1/saas/admin/organizations/"+principal.TenantID, map[string]string{"name": "Admin", "status": "disabled"}, principal)
	expect(t, response, 409)
}
