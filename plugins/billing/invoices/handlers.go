package invoices

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/plugins/billing/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

// HandleIssue implements the issueInvoice method of orion.io/billing.invoice.
func (s *Service) HandleIssue(ctx context.Context, req *plugin.ServiceRequest) (*plugin.ServiceResponse, error) {
	var input struct {
		ProjectID string `json:"projectId"`
		Period    string `json:"period"`
	}
	if err := json.Unmarshal(req.Payload, &input); err != nil {
		return billing.ServiceError("INVALID_PAYLOAD", err), nil
	}
	invoice, err := s.Issue(ctx, input.ProjectID, input.Period)
	if err != nil {
		code := "INVALID_INPUT"
		if errors.Is(err, ErrAlreadyIssued) {
			code = "ALREADY_ISSUED"
		}
		return billing.ServiceError(code, err), nil
	}
	return billing.ServiceOK(map[string]interface{}{
		"invoiceId": invoice.ID,
		"period":    invoice.Period,
		"total":     invoice.Total,
		"status":    invoice.Status,
	}), nil
}

// HandleGet implements the getInvoice method of orion.io/billing.invoice.
func (s *Service) HandleGet(ctx context.Context, req *plugin.ServiceRequest) (*plugin.ServiceResponse, error) {
	var input struct {
		InvoiceID string `json:"invoiceId"`
	}
	if err := json.Unmarshal(req.Payload, &input); err != nil {
		return billing.ServiceError("INVALID_PAYLOAD", err), nil
	}
	invoice, err := s.Get(ctx, input.InvoiceID)
	if err != nil {
		code := "INVALID_INPUT"
		if errors.Is(err, store.ErrNotFound) {
			code = "NOT_FOUND"
		}
		return billing.ServiceError(code, err), nil
	}
	return billing.ServiceOK(map[string]interface{}{
		"invoiceId": invoice.ID,
		"period":    invoice.Period,
		"total":     invoice.Total,
		"status":    invoice.Status,
	}), nil
}
