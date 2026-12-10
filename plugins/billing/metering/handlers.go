package metering

import (
	"context"
	"encoding/json"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/sdk/go/plugin"
)

// HandleRecordUsage implements the recordUsage method of
// orion.io/billing.metering.
func (r *Recorder) HandleRecordUsage(ctx context.Context, req *plugin.ServiceRequest) (*plugin.ServiceResponse, error) {
	var input struct {
		ProjectID string  `json:"projectId"`
		Metric    string  `json:"metric"`
		Quantity  float64 `json:"quantity"`
		Unit      string  `json:"unit"`
		Period    string  `json:"period"`
	}
	if err := json.Unmarshal(req.Payload, &input); err != nil {
		return billing.ServiceError("INVALID_PAYLOAD", err), nil
	}
	usage, err := r.Record(ctx, Input{
		ProjectID: input.ProjectID,
		Metric:    input.Metric,
		Quantity:  input.Quantity,
		Unit:      input.Unit,
		Period:    input.Period,
		Ref:       req.RequestID,
	})
	if err != nil {
		return billing.ServiceError("INVALID_INPUT", err), nil
	}
	return billing.ServiceOK(map[string]interface{}{
		"accepted": true,
		"usageId":  usage.ID,
		"cost":     usage.Cost,
	}), nil
}
