package saas

import (
	"testing"

	"golang.org/x/crypto/bcrypt"
	"hypercdr-platform/platform/backend/pkg/platform"
)

func TestCreateTestOrganization(t *testing.T) {
	s, _ := newTestService(t)
	admin := systemPrincipal(t, s)
	const path = "/api/v1/saas/admin/test-organizations"
	input := map[string]string{"name": "Automation organization", "email": "test-admin@example.test", "password": "FixturePassword123"}
	expect(t, call(t, s, "POST", path, input, admin), 404)
	s.cfg.TestOrganizations = true
	expect(t, call(t, s, "POST", path, input, platform.Principal{Role: "admin"}), 403)
	expect(t, call(t, s, "POST", path, input, admin), 201)
	expect(t, call(t, s, "POST", path, input, admin), 409)

	var hash string
	var validAccount bool
	err := s.db.QueryRow(`select password_hash, email is null and email_verified_at is null
		and role='admin' and status='active' and not is_system_admin and not must_change_password
		from users where username=$1`, input["email"]).Scan(&hash, &validAccount)
	if err != nil || !validAccount || bcrypt.CompareHashAndPassword([]byte(hash), []byte(input["password"])) != nil {
		t.Fatalf("test administrator was not provisioned correctly: %v", err)
	}
	var count int
	if err := s.db.QueryRow(`select count(*) from resource_scopes where name=$1`, input["name"]).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one organization after duplicate attempt, got %d: %v", count, err)
	}
}
