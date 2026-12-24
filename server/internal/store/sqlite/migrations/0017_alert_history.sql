-- Alert history (T13.4): the history list reads alert_events newest first
-- with keyset paging on (created_at, id), over all agents, one agent or
-- one rule, and sums up each event's deliveries from delivery_outbox. The
-- prune deletes old events whose deliveries no longer wait; their outbox
-- items and attempts go with them (ON DELETE CASCADE). The retention
-- value itself is stored in the settings table under "retention".

DROP INDEX idx_alert_events_created_at;
CREATE INDEX idx_alert_events_history ON alert_events (created_at, id);
CREATE INDEX idx_alert_events_agent_history ON alert_events (agent_id, created_at, id);
CREATE INDEX idx_alert_events_origin_history ON alert_events (origin_rule_id, created_at, id);

-- Replaces the event index with one that also answers "does this event
-- still have a waiting delivery" from the index alone.
DROP INDEX idx_delivery_outbox_event_id;
CREATE INDEX idx_delivery_outbox_event_state ON delivery_outbox (event_id, state);
