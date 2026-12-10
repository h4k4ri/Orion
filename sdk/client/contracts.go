package orion

import (
	"context"
	"errors"
	"net/url"
)

// ContractsService discovers contracts (/v1/contracts).
type ContractsService struct{ c *Client }

// List returns every registered contract summary.
func (s *ContractsService) List() ([]Contract, error) {
	var out struct {
		Contracts []Contract `json:"contracts"`
	}
	if err := s.c.get(context.Background(), "/v1/contracts", nil, &out); err != nil {
		return nil, err
	}
	return out.Contracts, nil
}

// Get returns one contract detail, including its definition, from the three
// path segments {namespace}/{name}/{version} (the kind "namespace/name" is
// split into separate segments, never escaped as a single one).
func (s *ContractsService) Get(namespace, name, version string) (*Contract, error) {
	if namespace == "" || name == "" || version == "" {
		return nil, errors.New("orion: namespace, name and version are required")
	}
	path := "/v1/contracts/" + url.PathEscape(namespace) + "/" + url.PathEscape(name) + "/" + url.PathEscape(version)
	var out struct {
		Contract *Contract `json:"contract"`
	}
	if err := s.c.get(context.Background(), path, nil, &out); err != nil {
		return nil, err
	}
	if out.Contract == nil {
		return nil, missingField("contract")
	}
	return out.Contract, nil
}
