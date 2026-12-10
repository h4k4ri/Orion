// Package events holds the local wire types of the Orion event envelope and
// the billing consumer. It deliberately does not import the core event bus:
// the plugin only sees the envelope delivered by the SDK.
package events

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/plugins/billing/metering"
	"github.com/horizon/orion/plugins/billing/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

// Event types consumed by the billing plugin.
const (
	TypeUsageRecorded   = "orion.io/usage.recorded"
	TypeResourceCreated = "orion.io/resource.created"
	TypeResourceDeleted = "orion.io/resource.deleted"
)

// Envelope is the wire shape shared by every Orion event. Field names match
// contracts/specs/v1/events/*.yaml.
type Envelope struct {
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	Version       string          `json:"version"`
	Source        string          `json:"source"`
	ProjectID     string          `json:"projectId"`
	ResourceID    string          `json:"resourceId"`
	Timestamp     time.Time       `json:"timestamp"`
	CorrelationID string          `json:"correlationId"`
	Data          json.RawMessage `json:"data"`
}

// Decode parses a raw event payload into an envelope.
func Decode(raw []byte) (Envelope, error) {
	var envelope Envelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return Envelope{}, fmt.Errorf("events: decode envelope: %w", err)
	}
	return envelope, nil
}

// FromEvent adapts the SDK event to the local wire type without importing
// any core package.
func FromEvent(event *plugin.Event) Envelope {
	if event == nil {
		return Envelope{}
	}
	envelope := Envelope{
		ID:            event.ID,
		Type:          event.Type,
		Version:       event.Version,
		Source:        event.Source,
		ProjectID:     event.ProjectID,
		ResourceID:    event.ResourceID,
		Timestamp:     event.Timestamp,
		CorrelationID: event.CorrelationID,
	}
	if len(event.Data) > 0 {
		envelope.Data = append(json.RawMessage(nil), event.Data...)
	}
	return envelope
}

// UsageRecorder records one usage sample; it is satisfied by
// metering.Recorder.
type UsageRecorder interface {
	Record(ctx context.Context, in metering.Input) (store.Usage, error)
}

// Consumer applies billing to delivered events. Deliveries are deduplicated
// by event id, so a redelivered event never records usage twice.
type Consumer struct {
	mu   sync.Mutex
	seen map[string]struct{}

	usage  UsageRecorder
	log    *log.Logger
	active atomic.Int64
}

// NewConsumer returns a consumer recording usage through usage.
func NewConsumer(usage UsageRecorder, logger *log.Logger) *Consumer {
	if logger == nil {
		logger = log.Default()
	}
	return &Consumer{
		seen:  make(map[string]struct{}),
		usage: usage,
		log:   logger,
	}
}

// Consume applies one event. It reports whether the event was processed:
// false means the event id was already handled and the delivery was ignored.
func (c *Consumer) Consume(ctx context.Context, envelope Envelope) (bool, error) {
	if envelope.ID != "" {
		c.mu.Lock()
		if _, duplicate := c.seen[envelope.ID]; duplicate {
			c.mu.Unlock()
			c.log.Printf("billing: ignoring duplicate event %s (%s)", envelope.ID, envelope.Type)
			return false, nil
		}
		c.seen[envelope.ID] = struct{}{}
		c.mu.Unlock()
	}

	switch envelope.Type {
	case TypeUsageRecorded:
		input, err := usageInput(envelope)
		if err != nil {
			return true, fmt.Errorf("events: usage event %s: %w", envelope.ID, err)
		}
		if _, err := c.usage.Record(ctx, input); err != nil {
			return true, fmt.Errorf("events: record usage from %s: %w", envelope.ID, err)
		}
		c.log.Printf("billing: recorded usage from event %s (%s)", envelope.ID, input.Metric)
	case TypeResourceCreated:
		// Resource events only feed the active resource counter used by
		// reports; no billing movement is booked for them.
		c.active.Add(1)
		c.log.Printf("billing: resource %s created in project %s", envelope.ResourceID, envelope.ProjectID)
	case TypeResourceDeleted:
		c.log.Printf("billing: resource %s deleted in project %s", envelope.ResourceID, envelope.ProjectID)
	default:
		c.log.Printf("billing: ignoring unsupported event type %q", envelope.Type)
	}
	return true, nil
}

// ConsumeEvent is the SDK handler registered for every subscription.
func (c *Consumer) ConsumeEvent(ctx context.Context, event *plugin.Event) error {
	_, err := c.Consume(ctx, FromEvent(event))
	return err
}

// Seen reports whether an event id has already been handled.
func (c *Consumer) Seen(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, seen := c.seen[id]
	return seen
}

// ActiveResources returns the number of resources created by delivered
// events.
func (c *Consumer) ActiveResources() int64 {
	return c.active.Load()
}

// usageInput maps an orion.io/usage.recorded payload to a metering sample.
// The period comes from periodStart when present, otherwise from the event
// timestamp.
func usageInput(envelope Envelope) (metering.Input, error) {
	var data struct {
		Metric      string  `json:"metric"`
		Quantity    float64 `json:"quantity"`
		Unit        string  `json:"unit"`
		PeriodStart string  `json:"periodStart"`
	}
	if len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, &data); err != nil {
			return metering.Input{}, fmt.Errorf("decode data: %w", err)
		}
	}
	period := ""
	switch {
	case data.PeriodStart != "":
		parsed, err := time.Parse(time.RFC3339, data.PeriodStart)
		if err != nil {
			return metering.Input{}, fmt.Errorf("invalid periodStart %q: %w", data.PeriodStart, err)
		}
		period = billing.PeriodOf(parsed)
	case !envelope.Timestamp.IsZero():
		period = billing.PeriodOf(envelope.Timestamp)
	}
	return metering.Input{
		ProjectID: envelope.ProjectID,
		Metric:    data.Metric,
		Quantity:  data.Quantity,
		Unit:      data.Unit,
		Period:    period,
		Ref:       envelope.ID,
	}, nil
}
