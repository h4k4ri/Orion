-- Orion durable events (Phase 3: event sourcing basics)
-- Append-only event log + transactional outbox for at-least-once publication.

-- ============================================================
-- EVENTS
-- ============================================================

CREATE TABLE events (
    id TEXT PRIMARY KEY,                    -- Event envelope ID (UUID), dedup key for Append
    type TEXT NOT NULL,                    -- e.g., orion.io/resource.created
    version TEXT NOT NULL,                  -- e.g., v1
    source TEXT NOT NULL,                   -- emitting component (e.g., orion.core)
    tenant_id TEXT,                         -- owning tenant (optional)
    project_id TEXT,                        -- owning project (optional)
    resource_id TEXT,                       -- affected resource (optional)
    correlation_id TEXT,                    -- originating request/operation key
    occurred_at TIMESTAMPTZ NOT NULL,       -- RFC 3339 timestamp of the event
    data JSONB,                             -- event payload
    created_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE INDEX idx_events_type_occurred_at ON events(type, occurred_at);
CREATE INDEX idx_events_project_occurred_at ON events(project_id, occurred_at);

-- ============================================================
-- EVENT OUTBOX
-- ============================================================
-- Rows are claimed by the dispatcher, appended to events (idempotent by id),
-- published, then marked published. attempts/last_error track retries; a row
-- whose attempts reach maxAttempts is retired by the dispatcher.

CREATE TABLE event_outbox (
    id TEXT PRIMARY KEY,                    -- Event ID (1:1 with events.id)
    event JSONB NOT NULL,                   -- full envelope awaiting publication
    attempts INT NOT NULL DEFAULT 0,
    last_error TEXT,
    published_at TIMESTAMPTZ,               -- NULL while pending
    created_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE INDEX idx_event_outbox_published_created ON event_outbox(published_at, created_at);
