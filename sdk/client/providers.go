package orion

import (
	"context"
	"encoding/json"
	"net/url"
)

// ProviderRegistration is the body of POST /v1/providers. ProviderID and
// PluginID are required by the API.
type ProviderRegistration struct {
	ProviderID string          `json:"providerId"`
	PluginID   string          `json:"pluginId"`
	NodeID     string          `json:"nodeId,omitempty"`
	Endpoint   string          `json:"endpoint,omitempty"`
	Config     json.RawMessage `json:"config,omitempty"`
}

// ProvidersService manages providers (/v1/providers).
type ProvidersService struct{ c *Client }

// List returns every provider of the repository.
func (s *ProvidersService) List() ([]Provider, error) {
	var out struct {
		Providers []Provider `json:"providers"`
	}
	if err := s.c.get(context.Background(), "/v1/providers", nil, &out); err != nil {
		return nil, err
	}
	return out.Providers, nil
}

// Create persists a provider (201 {"provider":...}). A duplicate provider
// id answers 409 "already_exists" (*APIError).
func (s *ProvidersService) Create(reg ProviderRegistration) (*Provider, error) {
	var out struct {
		Provider *Provider `json:"provider"`
	}
	if err := s.c.post(context.Background(), "/v1/providers", reg, nil, &out); err != nil {
		return nil, err
	}
	if out.Provider == nil {
		return nil, missingField("provider")
	}
	return out.Provider, nil
}

// Delete removes a provider (204). Deleting a missing provider answers 404.
func (s *ProvidersService) Delete(id string) error {
	return s.c.delete(context.Background(), "/v1/providers/"+url.PathEscape(id), nil)
}
