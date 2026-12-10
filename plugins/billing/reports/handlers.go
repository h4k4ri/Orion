package reports

import (
	"context"
	"encoding/json"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/sdk/go/plugin"
)

// HandleGetProjectCosts implements the getProjectCosts method of
// orion.io/billing.report.
func (s *Service) HandleGetProjectCosts(ctx context.Context, req *plugin.ServiceRequest) (*plugin.ServiceResponse, error) {
	var input struct {
		ProjectID string `json:"projectId"`
		Period    string `json:"period"`
	}
	if err := json.Unmarshal(req.Payload, &input); err != nil {
		return billing.ServiceError("INVALID_PAYLOAD", err), nil
	}
	costs, err := s.GetProjectCosts(ctx, input.ProjectID, input.Period)
	if err != nil {
		return billing.ServiceError("INVALID_INPUT", err), nil
	}
	return billing.ServiceOK(costs), nil
}

// HandleGetCostBreakdown implements the getCostBreakdown method of
// orion.io/billing.report.
func (s *Service) HandleGetCostBreakdown(ctx context.Context, req *plugin.ServiceRequest) (*plugin.ServiceResponse, error) {
	var input struct {
		ProjectID string `json:"projectId"`
		Period    string `json:"period"`
		GroupBy   string `json:"groupBy"`
	}
	if err := json.Unmarshal(req.Payload, &input); err != nil {
		return billing.ServiceError("INVALID_PAYLOAD", err), nil
	}
	breakdown, err := s.GetCostBreakdown(ctx, input.ProjectID, input.Period, input.GroupBy)
	if err != nil {
		return billing.ServiceError("INVALID_INPUT", err), nil
	}
	return billing.ServiceOK(breakdown), nil
}
