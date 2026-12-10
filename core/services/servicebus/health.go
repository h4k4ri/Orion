package servicebus

import (
	"time"

	registry "github.com/horizon/orion/core/services/plugin_registry"
)

// HealthWindow is how recent a plugin heartbeat must be for the plugin to be
// considered available for invocation.
const HealthWindow = 30 * time.Second

// IsHealthy reports whether p's LastHeartbeat is within HealthWindow of now.
// A zero heartbeat (never seen) is unhealthy; a slightly future heartbeat
// within the window tolerates small clock skew.
func IsHealthy(p *registry.RegisteredPlugin, now time.Time) bool {
	if p == nil || p.LastHeartbeat.IsZero() {
		return false
	}
	age := now.Sub(p.LastHeartbeat)
	return age <= HealthWindow && age >= -HealthWindow
}
