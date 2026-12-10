package orion

import (
	"context"
	"encoding/json"
	"net/url"
)

// CreateResourceRequest is the body of POST /v1/resources. IdempotencyKey
// travels as the Idempotency-Key header and is never part of the body.
type CreateResourceRequest struct {
	Kind           string          `json:"kind"`
	Version        string          `json:"version"`
	ProviderID     string          `json:"providerId"`
	ProjectID      string          `json:"projectId"`
	Spec           json.RawMessage `json:"spec,omitempty"`
	IdempotencyKey string          `json:"-"`
}

// ResourcesService manages generic resources (/v1/resources).
type ResourcesService struct{ c *Client }

// Create starts the provisioning of a resource (202). When
// req.IdempotencyKey is set it is sent as the Idempotency-Key header so the
// API replays the first creation instead of provisioning twice.
func (s *ResourcesService) Create(req CreateResourceRequest) (*Resource, error) {
	var headers map[string]string
	if req.IdempotencyKey != "" {
		headers = map[string]string{"Idempotency-Key": req.IdempotencyKey}
	}
	var out struct {
		Resource *Resource `json:"resource"`
	}
	if err := s.c.post(context.Background(), "/v1/resources", req, headers, &out); err != nil {
		return nil, err
	}
	if out.Resource == nil {
		return nil, missingField("resource")
	}
	return out.Resource, nil
}

// Get returns one resource by id.
func (s *ResourcesService) Get(id string) (*Resource, error) {
	var out struct {
		Resource *Resource `json:"resource"`
	}
	if err := s.c.get(context.Background(), "/v1/resources/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	if out.Resource == nil {
		return nil, missingField("resource")
	}
	return out.Resource, nil
}

// List returns the resources of the tenant, optionally filtered by contract
// kind and project id (query parameters kind and projectId).
func (s *ResourcesService) List(kind, projectID string) ([]Resource, error) {
	query := url.Values{}
	if kind != "" {
		query.Set("kind", kind)
	}
	if projectID != "" {
		query.Set("projectId", projectID)
	}
	var out struct {
		Resources []Resource `json:"resources"`
	}
	if err := s.c.get(context.Background(), "/v1/resources", query, &out); err != nil {
		return nil, err
	}
	return out.Resources, nil
}

// Update replaces the desired spec of a resource (202).
func (s *ResourcesService) Update(id string, spec json.RawMessage) (*Resource, error) {
	body := struct {
		Spec json.RawMessage `json:"spec"`
	}{Spec: spec}
	var out struct {
		Resource *Resource `json:"resource"`
	}
	if err := s.c.patch(context.Background(), "/v1/resources/"+url.PathEscape(id), body, &out); err != nil {
		return nil, err
	}
	if out.Resource == nil {
		return nil, missingField("resource")
	}
	return out.Resource, nil
}

// Delete starts the deletion of a resource (202). Deleting an already
// deleted resource answers 409, surfaced as *APIError.
func (s *ResourcesService) Delete(id string) error {
	return s.c.delete(context.Background(), "/v1/resources/"+url.PathEscape(id), nil)
}

// Action starts a generic resource action (202 {"started":true}). A
// resource that already has an operation in flight answers 409.
func (s *ResourcesService) Action(id, action string, spec json.RawMessage, idempotencyKey string) (bool, error) {
	var headers map[string]string
	if idempotencyKey != "" {
		headers = map[string]string{"Idempotency-Key": idempotencyKey}
	}
	var body any
	if spec != nil {
		body = struct {
			Spec json.RawMessage `json:"spec"`
		}{Spec: spec}
	}
	var out struct {
		Started bool `json:"started"`
	}
	path := "/v1/resources/" + url.PathEscape(id) + "/actions/" + url.PathEscape(action)
	if err := s.c.post(context.Background(), path, body, headers, &out); err != nil {
		return false, err
	}
	return out.Started, nil
}
