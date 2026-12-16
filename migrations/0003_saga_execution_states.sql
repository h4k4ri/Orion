-- Orion Plugin Protocol v1.0 State Store
-- Fix: relationship_executions.state was constrained to OPERATION states
-- (RUNNING/SUCCEEDED/...) but the domain persists RELATIONSHIP states
-- (PREPARING/ACTIVE/DETACHING/...), so saga completion updates violated the
-- CHECK constraint on PostgreSQL. Align the constraint with
-- domain.RelationshipState (see docs/specs/ORI-SPEC-0002-v12.0-CG-ARQ.md).

ALTER TABLE relationship_executions DROP CONSTRAINT IF EXISTS valid_execution_state;

ALTER TABLE relationship_executions ADD CONSTRAINT valid_execution_state CHECK (state IN (
    'PENDING', 'PREPARING', 'ATTACHING', 'ACTIVE',
    'DETACHING', 'COMPENSATING', 'DELETED', 'ERROR'
));
