package saas

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
	"hypercdr-platform/platform/backend/pkg/platform"
)

func (s *Service) salesRequest(w http.ResponseWriter, r *http.Request, principal platform.Principal) {
	if !admin(w, principal) {
		return
	}
	if !s.cfg.SaaS {
		problem(w, 409, "subscription_mode_unavailable", "Sales requests are unavailable in this deployment.")
		return
	}
	var input struct {
		Email        string `json:"email"`
		Company      string `json:"company"`
		Nodes        int    `json:"nodes"`
		Requirements string `json:"requirements"`
	}
	if !decode(r, &input) {
		problem(w, 400, "invalid_request", "Enter your contact details.")
		return
	}
	email, valid := emailAddress(input.Email)
	input.Company, input.Requirements = strings.TrimSpace(input.Company), strings.TrimSpace(input.Requirements)
	if !valid || len(email) > 254 || len(input.Company) == 0 || len(input.Company) > 200 || input.Nodes < 1 || input.Nodes > 1000000 || len(input.Requirements) > 2000 {
		problem(w, 400, "invalid_request", "Enter a valid email, company, node count (1–1,000,000) and requirements up to 2,000 characters.")
		return
	}
	id := uuid.NewString()
	if _, err := s.db.ExecContext(r.Context(), `insert into tenant_sales_requests(id,tenant_id,actor_id,email,company,nodes,requirements) values($1,$2,$3,$4,$5,$6,$7)`, id, principal.TenantID, principal.ID, email, input.Company, input.Nodes, input.Requirements); err != nil {
		internal(w)
		return
	}
	s.audit(r, principal, "subscription.sales_requested", id, principal.TenantID)
	respond(w, http.StatusCreated, map[string]string{"id": id, "status": "recorded"})
}
