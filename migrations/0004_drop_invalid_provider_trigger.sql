-- Orion Plugin Protocol v1.0 State Store
-- Fix: the providers table has no updated_at column (it uses last_seen_at,
-- written explicitly by the store), so the BEFORE UPDATE trigger
-- providers_updated_at failed every provider UPDATE with:
--   record "new" has no field "updated_at"
-- Drop the invalid trigger.

DROP TRIGGER IF EXISTS providers_updated_at ON providers;
