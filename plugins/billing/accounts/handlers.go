package accounts

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/sdk/go/plugin"
)

// HandleCreate implements the create operation of orion.io/billing.account.
func (s *Service) HandleCreate(ctx context.Context, req *plugin.ResourceRequest) (*plugin.ResourceResponse, error) {
	var input struct {
		ProjectID string `json:"projectId"`
		Name      string `json:"name"`
	}
	if err := json.Unmarshal(req.Payload, &input); err != nil {
		return billing.ResourceError("INVALID_PAYLOAD", err), nil
	}
	account, err := s.Create(ctx, input.ProjectID, input.Name)
	if err != nil {
		return billing.ResourceError("INVALID_INPUT", err), nil
	}
	return billing.ResourceOK(map[string]interface{}{
		"accountId":     account.ID,
		"projectId":     account.ProjectID,
		"name":          account.Name,
		"creditBalance": account.CreditBalance,
	}), nil
}

// HandleDelete implements the delete operation of orion.io/billing.account.
// Deleting an unknown account reports success so the operation stays
// idempotent.
func (s *Service) HandleDelete(ctx context.Context, req *plugin.ResourceRequest) (*plugin.ResourceResponse, error) {
	var input struct {
		ResourceID string `json:"resourceId"`
		AccountID  string `json:"accountId"`
	}
	if err := json.Unmarshal(req.Payload, &input); err != nil {
		return billing.ResourceError("INVALID_PAYLOAD", err), nil
	}
	accountID := input.ResourceID
	if accountID == "" {
		accountID = input.AccountID
	}
	if accountID == "" {
		return billing.ResourceError("INVALID_INPUT", fmt.Errorf("resourceId is required")), nil
	}
	if err := s.Delete(ctx, accountID); err != nil {
		return billing.ResourceError("INVALID_INPUT", err), nil
	}
	return billing.ResourceOK(map[string]interface{}{"deleted": true}), nil
}
