package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPostgresStoreUserRegistrationAndPasswordReset(t *testing.T) {
	repo := newTestStore(t)
	user, err := repo.CreateUser(DefaultTenantID, "USER@example.com", "old-password")
	if err != nil || user.Email != "user@example.com" {
		t.Fatalf("create user: %#v, %v", user, err)
	}
	if !user.MustChangePassword {
		t.Fatal("new users must be required to change their temporary password")
	}
	if _, err := repo.CreateUser(DefaultTenantID, "user@example.com", "duplicate"); !errors.Is(err, ErrUserExists) {
		t.Fatalf("expected duplicate error, got %v", err)
	}
	token, found, err := repo.CreatePasswordResetToken("user@example.com", time.Minute)
	if err != nil || !found || token == "" {
		t.Fatalf("create reset token: %q, %v, %v", token, found, err)
	}
	resetUser, err := repo.ResetPassword(token, "new-password")
	if err != nil {
		t.Fatalf("reset password: %v", err)
	}
	if resetUser.MustChangePassword {
		t.Fatal("password recovery must clear the temporary-password requirement")
	}
	if _, ok, _ := repo.AuthenticateUser(UserAuthInput{Email: "user@example.com", Password: "new-password"}); !ok {
		t.Fatal("new password was not accepted")
	}
	if _, err := repo.ResetPassword(token, "reused"); !errors.Is(err, ErrResetInvalid) {
		t.Fatalf("expected one-time token rejection, got %v", err)
	}
}

func TestPasswordChangeRequirementCanBeClearedOrRestored(t *testing.T) {
	repo := newTestStore(t)
	users, _ := repo.ListUsers()
	admin := users[0]
	if admin.MustChangePassword {
		t.Fatal("built-in admin installed with a chosen password must not require an initial password change")
	}
	changed, found, err := repo.SetUserPassword(admin.ID, "secure-password", false)
	if err != nil || !found || changed.MustChangePassword {
		t.Fatalf("own password change did not clear requirement: %#v, %v, %v", changed, found, err)
	}
	session, err := repo.CreatePlatformSession(admin.ID, time.Hour)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	reset, found, err := repo.SetUserPassword(admin.ID, "temporary-password", true)
	if err != nil || !found || !reset.MustChangePassword {
		t.Fatalf("administrator reset did not restore requirement: %#v, %v, %v", reset, found, err)
	}
	if _, valid, err := repo.AuthenticatePlatformSession(session.Token); err != nil || valid {
		t.Fatalf("temporary password reset must invalidate existing sessions: valid=%v err=%v", valid, err)
	}
}

func TestPostgresStoreGoogleUserLinksExistingEmail(t *testing.T) {
	repo := newTestStore(t)
	created, err := repo.CreateUser(DefaultTenantID, "user@example.com", "password")
	if err != nil {
		t.Fatal(err)
	}
	linked, err := repo.FindOrCreateGoogleUser("USER@example.com")
	if err != nil || linked.ID != created.ID {
		t.Fatalf("expected existing account link: %#v, %v", linked, err)
	}
}

func TestUserThemeIsAccountScopedAndSurvivesProfileUpdate(t *testing.T) {
	repo := newTestStore(t)
	admin, found, err := repo.GetUser(testAdmin(t, repo).ID)
	if err != nil || !found || admin.Theme != "light" {
		t.Fatalf("default admin theme: %#v, found=%v err=%v", admin, found, err)
	}
	other, err := repo.CreateUser(DefaultTenantID, "other@example.com", "password")
	if err != nil {
		t.Fatal(err)
	}
	changed, found, err := repo.SetUserTheme(admin.ID, "dark")
	if err != nil || !found || changed.Theme != "dark" {
		t.Fatalf("save theme: %#v, %v, %v", changed, found, err)
	}
	if _, _, err := repo.SetUserTheme(admin.ID, "system"); !errors.Is(err, ErrInvalidTheme) {
		t.Fatalf("invalid theme accepted: %v", err)
	}
	updated, found, err := repo.UpdateUser(UserUpdateInput{ID: admin.ID, TenantID: admin.TenantID, Email: admin.Email, DisplayName: "Admin", Role: admin.Role, Status: admin.Status})
	if err != nil || !found || updated.Theme != "dark" {
		t.Fatalf("profile update lost theme: %#v, %v, %v", updated, found, err)
	}
	separate, found, err := repo.GetUser(other.ID)
	if err != nil || !found || separate.Theme != "light" {
		t.Fatalf("other account inherited theme: %#v, %v, %v", separate, found, err)
	}
}

func TestTenantAndSystemAdminMetadataStayConsistent(t *testing.T) {
	repo := newTestStore(t)

	tenants, err := repo.ListTenants()
	if err != nil || len(tenants) != 1 {
		t.Fatalf("list tenants: %#v, %v", tenants, err)
	}
	if tenants[0].Name != "Admin" || tenants[0].UserCount != 1 {
		t.Fatalf("default tenant metadata is inconsistent: %#v", tenants[0])
	}

	users, err := repo.ListUsers()
	if err != nil || len(users) != 1 {
		t.Fatalf("list users: %#v, %v", users, err)
	}
	admin := users[0]
	if admin.TenantName != "Admin" {
		t.Fatalf("admin tenant name=%q want Admin", admin.TenantName)
	}

	updated, found, err := repo.UpdateUser(UserUpdateInput{
		ID: admin.ID, TenantID: DefaultTenantID, Email: "changed@example.com",
		DisplayName: "Platform Administrator", Role: "operator", Status: "disabled",
	})
	if err != nil || !found {
		t.Fatalf("update admin: %#v, %v, %v", updated, found, err)
	}
	if updated.DisplayName != "Platform Administrator" || updated.TenantID != DefaultTenantID || updated.Username != DefaultAdminEmail || updated.Email != "" || updated.Role != "admin" || updated.Status != "active" {
		t.Fatalf("protected admin fields changed unexpectedly: %#v", updated)
	}
}

func TestTenantDescriptionPersistsAndIsLimited(t *testing.T) {
	repo := newTestStore(t)
	tenant, err := repo.CreateTenant(TenantInput{Name: "Customer", Description: "Customer production workloads", Status: "active"})
	if err != nil || tenant.Description != "Customer production workloads" {
		t.Fatalf("create tenant description: %#v, %v", tenant, err)
	}
	if _, err := repo.CreateTenant(TenantInput{Name: "Too long", Description: strings.Repeat("x", 501)}); err == nil {
		t.Fatal("expected tenant description length validation")
	}
}

func TestBoundEmailUniquenessLoginAliasesAndPasswordRecovery(t *testing.T) {
	repo := newTestStore(t)
	admin := testAdmin(t, repo)
	if admin.Username != "admin" || admin.Email != "" || admin.EmailVerifiedAt != nil {
		t.Fatalf("fresh admin: %#v", admin)
	}
	if _, found, err := repo.CreatePasswordResetToken("admin", time.Minute); err != nil || found {
		t.Fatal("unbound admin must not receive reset tokens")
	}
	user, err := repo.CreateUser(DefaultTenantID, "original@example.test", "Password123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.db.Exec(`update users set email='changed@example.test',email_verified_at=now() where id=$1`, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.db.Exec(`update users set email='CHANGED@example.test',email_verified_at=now() where id=$1`, admin.ID); err == nil {
		t.Fatal("non-normalized conflicting address accepted")
	}
	if _, err = repo.db.Exec(`update users set email='changed@example.test',email_verified_at=now() where id=$1`, admin.ID); err == nil {
		t.Fatal("duplicate bound email accepted")
	}
	if _, err = repo.CreateUser(DefaultTenantID, "changed@example.test", "Password123"); !errors.Is(err, ErrUserExists) {
		t.Fatalf("bound email reused as account: %v", err)
	}
	for _, login := range []string{"original@example.test", "CHANGED@example.test"} {
		got, ok, err := repo.AuthenticateUser(UserAuthInput{Email: login, Password: "Password123"})
		if err != nil || !ok || got.ID != user.ID {
			t.Fatalf("alias %s: %v", login, err)
		}
	}
	if _, found, err := repo.CreatePasswordResetToken("original@example.test", time.Minute); err != nil || found {
		t.Fatal("login username must not be treated as bound recovery address")
	}
	token, found, err := repo.CreatePasswordResetToken("changed@example.test", time.Minute)
	if err != nil || !found {
		t.Fatalf("bound email reset: %v", err)
	}
	if got, err := repo.ResetPassword(token, "NewPassword123"); err != nil || got.ID != user.ID {
		t.Fatalf("wrong reset account: %#v %v", got, err)
	}
}
