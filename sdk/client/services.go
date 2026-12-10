package orion

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// ServicesService discovers and invokes services (/v1/services).
type ServicesService struct{ c *Client }

// List returns the contract kind/version entries with the plugins that
// implement them.
func (s *ServicesService) List() ([]ServiceInfo, error) {
	var out struct {
		Services []ServiceInfo `json:"services"`
	}
	if err := s.c.get(context.Background(), "/v1/services", nil, &out); err != nil {
		return nil, err
	}
	return out.Services, nil
}

// Invoke calls a service method synchronously through
// POST /v1/services/{namespace}/{name}/{version}/invoke/{method}.
//
// kind must be a single "namespace/name" pair; it is split into the two
// path segments the handler expects (the slash is never escaped).
//
// The result is the invoke envelope: success reports whether the plugin
// answered successfully, result carries the raw output (only present on
// success), apiErr carries the {"code","message"} failure detail of the
// plugin, and err reports transport failures or non-2xx HTTP answers such
// as 404 "no_implementation" (*APIError).
func (s *ServicesService) Invoke(ctx context.Context, kind, version, method string, input any) (bool, json.RawMessage, *OrionError, error) {
	path, err := servicePath("/v1/services", kind, version, "/invoke/"+url.PathEscape(method))
	if err != nil {
		return false, nil, nil, err
	}
	var body any
	if input != nil {
		body = struct {
			Input any `json:"input"`
		}{Input: input}
	}
	var out struct {
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
		Error   *OrionError     `json:"error"`
	}
	if err := s.c.post(ctx, path, body, nil, &out); err != nil {
		return false, nil, nil, err
	}
	return out.Success, out.Result, out.Error, nil
}

// servicePath builds "<prefix>/{namespace}/{name}/{version}<suffix>" from a
// kind of the form "namespace/name". The handler reads three separate
// segments, so the internal slash of the kind must NOT be escaped; every
// other segment is escaped with url.PathEscape.
func servicePath(prefix, kind, version, suffix string) (string, error) {
	namespace, name, found := strings.Cut(kind, "/")
	if !found || namespace == "" || name == "" || strings.Contains(name, "/") {
		return "", fmt.Errorf("orion: kind %q must be \"namespace/name\"", kind)
	}
	return prefix + "/" + url.PathEscape(namespace) + "/" + url.PathEscape(name) +
		"/" + url.PathEscape(version) + suffix, nil
}
