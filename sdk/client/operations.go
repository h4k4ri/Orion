package orion

import (
	"context"
	"net/url"
)

// OperationsService reads and cancels generic operations
// (/v1/operations/{operationID}).
type OperationsService struct{ c *Client }

// Get returns an operation by id.
func (s *OperationsService) Get(id string) (*Operation, error) {
	var out struct {
		Operation *Operation `json:"operation"`
	}
	if err := s.c.get(context.Background(), "/v1/operations/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	if out.Operation == nil {
		return nil, missingField("operation")
	}
	return out.Operation, nil
}

// Cancel cancels an operation. Cancelling an operation that already
// finished answers 409 "invalid_state", surfaced as *APIError with
// IsConflict.
func (s *OperationsService) Cancel(id string) (*Operation, error) {
	var out struct {
		Operation *Operation `json:"operation"`
	}
	if err := s.c.post(context.Background(), "/v1/operations/"+url.PathEscape(id)+"/cancel", nil, nil, &out); err != nil {
		return nil, err
	}
	if out.Operation == nil {
		return nil, missingField("operation")
	}
	return out.Operation, nil
}
