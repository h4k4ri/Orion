package orion

import (
	"context"
	"errors"
	"net/url"
)

// OperationsService reads and cancels generic operations
// (/v1/operations and /v1/operations/{operationID}).
type OperationsService struct{ c *Client }

// ListByResource returns the operations recorded for one resource, newest
// first. The resource must belong to the token's tenant; unknown or foreign
// resources answer 404 (*APIError).
func (s *OperationsService) ListByResource(resourceID string) ([]Operation, error) {
	if resourceID == "" {
		return nil, errors.New("orion: resourceID is required")
	}
	query := url.Values{}
	query.Set("resourceId", resourceID)
	var out struct {
		Operations []Operation `json:"operations"`
	}
	if err := s.c.get(context.Background(), "/v1/operations", query, &out); err != nil {
		return nil, err
	}
	return out.Operations, nil
}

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
