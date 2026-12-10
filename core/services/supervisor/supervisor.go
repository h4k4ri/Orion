// Package supervisor performs periodic health checks of registered plugins.
//
// Policy: the supervisor only reports. It records health in the PluginRegistry
// and hands CheckResult values back to the caller; it never restarts,
// unregisters or otherwise remediates a plugin. Restart/remediation is the
// responsibility of the CLI or the external plugin manager.
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	registry "github.com/horizon/orion/core/services/plugin_registry"
)

const (
	// DefaultInterval is the default period between health check rounds.
	DefaultInterval = 30 * time.Second
	// DefaultTimeout is the default per-plugin health check deadline.
	DefaultTimeout = 5 * time.Second
)

// CheckResult is the outcome of a single plugin health check. Results are
// returned to the caller rather than logged, so the caller decides how to
// report them.
//
// Err is non-nil only when the check itself could not complete (transport
// error, timeout, empty response). A plugin that answers "unhealthy" has
// Err == nil, State == HealthUnhealthy and the detail in Message.
type CheckResult struct {
	PluginID string
	State    string
	Message  string
	Err      error
}

// Supervisor checks the health of every registered plugin on a fixed interval.
type Supervisor struct {
	registry *registry.PluginRegistry
	interval time.Duration
	timeout  time.Duration
	// now is the injectable clock; it defaults to time.Now.
	now func() time.Time
}

// New builds a Supervisor. A non-positive interval falls back to
// DefaultInterval (30s) and a non-positive timeout to DefaultTimeout (5s).
func New(reg *registry.PluginRegistry, interval, timeout time.Duration) *Supervisor {
	if interval <= 0 {
		interval = DefaultInterval
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Supervisor{
		registry: reg,
		interval: interval,
		timeout:  timeout,
		now:      time.Now,
	}
}

// CheckOnce runs one health check round over every registered plugin, ordered
// by PluginID, and records the outcome in the registry. Each plugin gets its
// own context bounded by the supervisor timeout. The results are returned, one
// per plugin, in the same deterministic order.
func (s *Supervisor) CheckOnce(ctx context.Context) []CheckResult {
	plugins := s.registry.ListPlugins(ctx)
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].PluginID < plugins[j].PluginID })

	results := make([]CheckResult, 0, len(plugins))
	for _, p := range plugins {
		// The supervisor is shutting down: stop instead of marking the
		// remaining plugins unhealthy just because we are leaving.
		if ctx.Err() != nil {
			break
		}

		result := CheckResult{PluginID: p.PluginID}
		switch {
		case p.Client == nil:
			err := errors.New("plugin has no executor client")
			result.State, result.Message, result.Err = registry.HealthUnhealthy, err.Error(), err
		default:
			checkCtx, cancel := context.WithTimeout(ctx, s.timeout)
			resp, err := p.Client.HealthCheck(checkCtx, &registry.HealthCheckRequest{})
			cancel()
			result.State, result.Message, result.Err = classify(p.PluginID, resp, err)
		}

		// Plugins unregistered between listing and recording are skipped:
		// there is no state left to update.
		_ = s.registry.SetHealth(p.PluginID, result.State, result.Message)
		if result.State == registry.HealthHealthy {
			_ = s.registry.UpdateHeartbeat(ctx, p.PluginID)
		}
		results = append(results, result)
	}
	return results
}

// classify maps a health check response (or transport error) onto a health
// state. The registry response reports health through Status ("HEALTHY" /
// "UNHEALTHY", mapped from the plugin's proto Healthy flag by the registry's
// gRPC client) and carries the plugin's detail message under
// Details["message"].
func classify(pluginID string, resp *registry.HealthCheckResponse, err error) (state string, message string, checkErr error) {
	switch {
	case err != nil:
		return registry.HealthUnhealthy, err.Error(), err
	case resp == nil:
		checkErr := errors.New("empty health check response")
		return registry.HealthUnhealthy, checkErr.Error(), checkErr
	}
	message = resp.Details["message"]
	if resp.Status == registry.HealthHealthy {
		return registry.HealthHealthy, message, nil
	}
	if message == "" {
		message = fmt.Sprintf("health check reported status %q", resp.Status)
	}
	return registry.HealthUnhealthy, message, nil
}

// Run checks every registered plugin on each tick until ctx is cancelled, then
// returns. The ticker is stopped on return, so no goroutine or timer leaks
// after cancellation.
func (s *Supervisor) Run(ctx context.Context) {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.CheckOnce(ctx)
		}
	}
}

// Healthy returns the sorted plugin IDs currently recorded as HEALTHY.
func (s *Supervisor) Healthy() []string {
	return s.pluginIDsByState(registry.HealthHealthy)
}

// Unhealthy returns the sorted plugin IDs currently recorded as UNHEALTHY.
// Plugins still in UNKNOWN state appear in neither list.
func (s *Supervisor) Unhealthy() []string {
	return s.pluginIDsByState(registry.HealthUnhealthy)
}

func (s *Supervisor) pluginIDsByState(state string) []string {
	plugins := s.registry.ListPlugins(context.Background())
	ids := make([]string, 0, len(plugins))
	for _, p := range plugins {
		// Read through the registry lock instead of dereferencing the
		// plugin pointer directly.
		current, _, _, err := s.registry.Health(p.PluginID)
		if err != nil {
			continue
		}
		if current == state {
			ids = append(ids, p.PluginID)
		}
	}
	sort.Strings(ids)
	return ids
}
