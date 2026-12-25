-- Slack and Apprise destinations (T13.5): the type check takes the two
-- new types.

ALTER TABLE alert_destinations DROP CONSTRAINT alert_destinations_type_check;
ALTER TABLE alert_destinations ADD CONSTRAINT alert_destinations_type_check
  CHECK (type IN ('discord', 'telegram', 'webhook', 'slack', 'apprise'));
