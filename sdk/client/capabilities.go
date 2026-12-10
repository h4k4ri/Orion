package orion

import "context"

// CapabilitiesService lists the capability declarations of every registered
// manifest (/v1/capabilities).
type CapabilitiesService struct{ c *Client }

// List returns one entry per contract kind/version with its capability map.
func (s *CapabilitiesService) List() ([]Capability, error) {
	var out struct {
		Capabilities []Capability `json:"capabilities"`
	}
	if err := s.c.get(context.Background(), "/v1/capabilities", nil, &out); err != nil {
		return nil, err
	}
	return out.Capabilities, nil
}
