package saas

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
	"hypercdr-platform/platform/backend/pkg/platform"
)

func (s *Service) createTestOrganization(w http.ResponseWriter, r *http.Request, p platform.Principal) {
	if !systemAdministrator(w, p) {
		return
	}
	var in struct {
		Name     string
		Email    string
		Password string
	}
	if !decode(r, &in) {
		problem(w, 400, "invalid_request", "Enter an organization name, administrator email and password.")
		return
	}
	name := strings.TrimSpace(in.Name)
	username, validEmail := emailAddress(in.Email)
	if name == "" || utf8.RuneCountInString(name) > 100 || !validEmail {
		problem(w, 400, "invalid_organization", "Enter an organization name of up to 100 characters and a valid administrator email.")
		return
	}
	if utf8.RuneCountInString(in.Password) < 8 || len(in.Password) > 72 {
		problem(w, 400, "invalid_password", "Use at least 8 characters, within 72 UTF-8 bytes.")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		internal(w)
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internal(w)
		return
	}
	defer tx.Rollback()
	organizationID, userID := uuid.NewString(), uuid.NewString()
	if _, err := tx.ExecContext(ctx, `insert into resource_scopes(id,name,status) values($1,$2,'active')`, organizationID, name); err != nil {
		internal(w)
		return
	}
	_, err = tx.ExecContext(ctx, `insert into users(id,tenant_id,username,password_hash,role,status,must_change_password,auth_provider)
		values($1,$2,$3,$4,'admin','active',false,'password')`, userID, organizationID, username, string(hash))
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			problem(w, 409, "account_already_has_organization", "This login email is already in use.")
			return
		}
		internal(w)
		return
	}
	if err := tx.Commit(); err != nil {
		internal(w)
		return
	}
	s.audit(r, p, "test_organization.created", organizationID, organizationID)
	respond(w, 201, map[string]string{"id": organizationID, "administratorId": userID})
}
