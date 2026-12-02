package store

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"hypercdr-platform/platform/backend/internal/migrations"
	"hypercdr-platform/platform/backend/internal/testdb"
)

func TestFreshDefaultOrganizationIdentity(t *testing.T) {
	ctx := context.Background()
	firstID := ""
	for index := 0; index < 2; index++ {
		databaseURL := testdb.New(t)
		repo, err := NewPostgresStore(ctx, databaseURL)
		if err != nil {
			t.Fatal(err)
		}
		defer repo.Close()
		id := repo.DefaultOrganizationID()
		parsed, err := uuid.Parse(id)
		if err != nil || parsed.Version() != 4 || parsed.Variant() != uuid.RFC4122 || id == DefaultTenantID || id == firstID {
			t.Fatalf("fresh organization must have an independent UUID v4: %q %v", id, err)
		}
		firstID = id
		admin := testAdmin(t, repo)
		if admin.TenantID != id || !admin.SystemAdmin {
			t.Fatalf("admin belongs to wrong organization: %+v", admin)
		}
		if deleted, protected, err := repo.DeleteTenant(id); err != nil || deleted || !protected {
			t.Fatalf("random default organization is not protected: %v %v %v", deleted, protected, err)
		}
		settings, err := repo.UpsertPlatformSettings(PlatformSettingsInput{ImageRegistry: "registry.example.test/hypercdr", AgentNamespace: "hypercdr-agent", VeleroVersion: "test"})
		if err != nil || settings.TenantID != id {
			t.Fatalf("platform settings use wrong organization: %+v %v", settings, err)
		}
		instance, err := uuid.Parse(settings.InstanceID)
		if err != nil || instance.Version() != 4 || settings.InstanceID == id {
			t.Fatalf("platform instance must be a separate UUID v4: %q %v", settings.InstanceID, err)
		}
		for _, open := range []func(context.Context, string) (*PostgresStore, error){NewPostgresStore, NewPostgresStoreWithoutMigrations} {
			reopened, err := open(ctx, databaseURL)
			if err != nil {
				t.Fatal(err)
			}
			if reopened.DefaultOrganizationID() != id {
				t.Fatal("reopening changed default organization")
			}
			reloaded, found, err := reopened.GetPlatformSettings()
			if err != nil || !found || reloaded.InstanceID != settings.InstanceID {
				t.Fatalf("reopening changed platform instance: %+v %v", reloaded, err)
			}
			reopened.Close()
		}
		var count int
		if err := repo.db.QueryRowContext(ctx, `select count(*) from resource_scopes`).Scan(&count); err != nil || count != 1 {
			t.Fatalf("initialization created extra organizations: %d %v", count, err)
		}
	}
}

func TestLegacyDefaultOrganizationMigration(t *testing.T) {
	ctx := context.Background()
	databaseURL := testdb.NewLegacy(t)
	existing, err := NewPostgresStore(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	adminID := testAdmin(t, existing).ID
	if _, err := existing.CreateAgentToken(DefaultTenantID, adminID, "legacy identity preservation", time.Hour); err != nil {
		t.Fatal(err)
	}
	existing.Close()
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `drop table platform_organization_identity; delete from schema_migrations where version='000067_default_organization_identity.sql'`); err != nil {
		t.Fatal(err)
	}
	before, err := NewPostgresStoreWithoutMigrations(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	if before.DefaultOrganizationID() != DefaultTenantID {
		t.Fatal("auxiliary process failed to preserve legacy identity")
	}
	before.Close()
	if err := migrations.Run(ctx, db); err != nil {
		t.Fatal(err)
	}
	repo, err := NewPostgresStore(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	admin := testAdmin(t, repo)
	if repo.DefaultOrganizationID() != DefaultTenantID || admin.TenantID != DefaultTenantID || admin.ID != adminID {
		t.Fatal("legacy organization identity changed")
	}
	var tokens int
	if err := repo.db.QueryRowContext(ctx, `select count(*) from agent_tokens where tenant_id=$1`, DefaultTenantID).Scan(&tokens); err != nil || tokens != 1 {
		t.Fatalf("legacy registration records changed: %d %v", tokens, err)
	}
}

func TestConcurrentDefaultOrganizationInitialization(t *testing.T) {
	ctx := context.Background()
	databaseURL := testdb.New(t)
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrations.Run(ctx, db); err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	results := make(chan string, 8)
	failures := make(chan error, 8)
	for index := 0; index < 8; index++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			repo := &PostgresStore{db: db}
			if err := repo.ensureDefaultTenant(ctx); err != nil {
				failures <- err
				return
			}
			results <- repo.DefaultOrganizationID()
		}()
	}
	workers.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	id := ""
	for result := range results {
		if id != "" && id != result {
			t.Fatal("concurrent initialization created different identities")
		}
		id = result
	}
	var count int
	if err := db.QueryRowContext(ctx, `select count(*) from resource_scopes`).Scan(&count); err != nil || count != 1 || id == "" {
		t.Fatalf("concurrent initialization created extra organizations: %d %v", count, err)
	}
}

func TestLegacyPlatformInstanceIdentityPreserved(t *testing.T) {
	repo := newTestStore(t)
	settings, err := repo.UpsertPlatformSettings(PlatformSettingsInput{InstanceID: "246f9be85a501c6e2171f40025176964", AgentNamespace: "hypercdr-agent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.Exec(`alter table platform_settings alter column platform_instance_id set default md5(random()::text || clock_timestamp()::text); delete from schema_migrations where version='000068_platform_instance_uuid.sql'`); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Run(context.Background(), repo.db); err != nil {
		t.Fatal(err)
	}
	after, found, err := repo.GetPlatformSettings()
	if err != nil || !found || after.InstanceID != settings.InstanceID {
		t.Fatalf("migration rewrote existing instance: %+v %v", after, err)
	}
	updated, err := repo.UpsertPlatformSettings(PlatformSettingsInput{InstanceID: uuid.NewString(), AgentNamespace: "hypercdr-agent"})
	if err != nil || updated.InstanceID != settings.InstanceID {
		t.Fatalf("configuration update rewrote instance: %+v %v", updated, err)
	}
}
