package store

import (
	"testing"
	"time"
)

func TestPlatformSessionRenewsOnlyForActivityAndStopsAtAbsoluteExpiry(t *testing.T) {
	repo := newTestStore(t)
	user, err := repo.CreateUser(DefaultTenantID, "session-renewal@example.com", "initial-test-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := repo.SetUserPassword(user.ID, "permanent-test-password", false); err != nil || !found {
		t.Fatalf("set password: found=%t err=%v", found, err)
	}
	session, err := repo.CreatePlatformSession(user.ID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := repo.AuthenticatePlatformSession(session.Token); err != nil || !found {
		t.Fatalf("authenticate session: found=%t err=%v", found, err)
	}
	var passiveExpiry time.Time
	hash := resetTokenDigest(session.Token)
	if err := repo.db.QueryRow("select expires_at from platform_sessions where token_hash=$1", hash).Scan(&passiveExpiry); err != nil {
		t.Fatal(err)
	}
	if delta := passiveExpiry.Sub(session.ExpiresAt); delta < -time.Millisecond || delta > time.Millisecond {
		t.Fatalf("passive request changed expiry by %s", delta)
	}

	renewed, found, err := repo.RenewPlatformSession(t.Context(), session.Token)
	if err != nil || !found || time.Until(renewed) < 59*time.Minute {
		t.Fatalf("renew session: expires=%v found=%t err=%v", renewed, found, err)
	}
	var hardExpiry time.Time
	if err := repo.db.QueryRow(`update platform_sessions set created_at=now()-interval '7 hours 59 minutes'
		where token_hash=$1 returning created_at+interval '8 hours'`, hash).Scan(&hardExpiry); err != nil {
		t.Fatal(err)
	}
	renewed, found, err = repo.RenewPlatformSession(t.Context(), session.Token)
	if err != nil || !found || !renewed.Equal(hardExpiry) {
		t.Fatalf("renewal exceeded absolute limit: got %v want %v found=%t err=%v", renewed, hardExpiry, found, err)
	}
	if _, err := repo.db.Exec("update platform_sessions set expires_at=now()-interval '1 second' where token_hash=$1", hash); err != nil {
		t.Fatal(err)
	}
	if _, found, err := repo.RenewPlatformSession(t.Context(), session.Token); err != nil || found {
		t.Fatalf("expired session renewed: found=%t err=%v", found, err)
	}
	replacement, err := repo.CreatePlatformSession(user.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := repo.SetUserPassword(user.ID, "new-test-password", false); err != nil || !found {
		t.Fatalf("change password: found=%t err=%v", found, err)
	}
	if _, found, err := repo.RenewPlatformSession(t.Context(), replacement.Token); err != nil || found {
		t.Fatalf("revoked session renewed: found=%t err=%v", found, err)
	}
}
