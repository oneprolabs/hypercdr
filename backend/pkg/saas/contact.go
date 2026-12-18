package saas

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
)

func (s *Service) contactRequest(w http.ResponseWriter, r *http.Request) {
	var input struct {
		InquiryType string `json:"inquiryType"`
		Name        string `json:"name"`
		Company     string `json:"company"`
		Email       string `json:"email"`
		Phone       string `json:"phone"`
		Country     string `json:"country"`
		Message     string `json:"message"`
	}
	if !decode(r, &input) {
		problem(w, http.StatusBadRequest, "invalid_request", "Enter valid contact details.")
		return
	}
	input.InquiryType = strings.TrimSpace(input.InquiryType)
	input.Name, input.Company = strings.TrimSpace(input.Name), strings.TrimSpace(input.Company)
	input.Phone, input.Country, input.Message = strings.TrimSpace(input.Phone), strings.TrimSpace(input.Country), strings.TrimSpace(input.Message)
	email, valid := emailAddress(input.Email)
	if !valid || len(email) > 254 || len(input.InquiryType) == 0 || len(input.InquiryType) > 80 || len(input.Name) == 0 || len(input.Name) > 120 || len(input.Company) == 0 || len(input.Company) > 200 || len(input.Phone) > 80 || len(input.Country) > 100 || len(input.Message) > 4000 {
		problem(w, http.StatusBadRequest, "invalid_request", "Enter a valid name, company and email. Message fields must be within their length limits.")
		return
	}
	id := uuid.NewString()
	_, err := s.db.ExecContext(r.Context(), `insert into contact_requests(id,inquiry_type,name,company,email,phone,country,message) values($1,$2,$3,$4,$5,$6,$7,$8)`, id, input.InquiryType, input.Name, input.Company, email, input.Phone, input.Country, input.Message)
	if err != nil {
		internal(w)
		return
	}
	respond(w, http.StatusCreated, map[string]string{"id": id, "status": "recorded"})
}
