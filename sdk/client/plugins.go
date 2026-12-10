package orion

import (
	"context"
	"encoding/json"
	"net/url"
)

// PluginRegistration is the body of POST /v1/plugins. Manifest is the raw
// plugin manifest object ({"name","version","implements",...}).
type PluginRegistration struct {
	Name     string          `json:"name"`
	Version  string          `json:"version"`
	Vendor   string          `json:"vendor,omitempty"`
	Endpoint string          `json:"endpoint,omitempty"`
	Manifest json.RawMessage `json:"manifest,omitempty"`
}

// PluginsService manages plugin registration (/v1/plugins).
type PluginsService struct{ c *Client }

// List returns every registered plugin with its health and unmet requires.
func (s *PluginsService) List() ([]Plugin, error) {
	var out struct {
		Plugins []Plugin `json:"plugins"`
	}
	if err := s.c.get(context.Background(), "/v1/plugins", nil, &out); err != nil {
		return nil, err
	}
	return out.Plugins, nil
}

// Get returns one plugin by id. Unknown ids answer 404 "plugin_not_found".
func (s *PluginsService) Get(id string) (*Plugin, error) {
	var out struct {
		Plugin *Plugin `json:"plugin"`
	}
	if err := s.c.get(context.Background(), "/v1/plugins/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	if out.Plugin == nil {
		return nil, missingField("plugin")
	}
	return out.Plugin, nil
}

// Register registers a plugin from its manifest and returns the assigned
// plugin id (201 {"pluginId":...}). An invalid manifest answers 400
// "invalid_plugin" (*APIError).
func (s *PluginsService) Register(reg PluginRegistration) (string, error) {
	var out struct {
		PluginID string `json:"pluginId"`
	}
	if err := s.c.post(context.Background(), "/v1/plugins", reg, nil, &out); err != nil {
		return "", err
	}
	if out.PluginID == "" {
		return "", missingField("pluginId")
	}
	return out.PluginID, nil
}

// Delete unregisters a plugin (204). Unknown ids answer 404.
func (s *PluginsService) Delete(id string) error {
	return s.c.delete(context.Background(), "/v1/plugins/"+url.PathEscape(id), nil)
}
