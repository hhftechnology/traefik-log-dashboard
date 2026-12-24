-- Notification channels (T13.3): a destination's webhook URL or Telegram
-- bot token is sealed in url under the server's secret key, never stored
-- in the clear; secret_key_id names that key so a changed key is noticed.
-- chat_id is the Telegram chat, target the redacted form the API shows.

ALTER TABLE alert_destinations ADD COLUMN chat_id TEXT NOT NULL DEFAULT '';
ALTER TABLE alert_destinations ADD COLUMN secret_key_id TEXT COLLATE "C" NOT NULL DEFAULT '';
ALTER TABLE alert_destinations ADD COLUMN target TEXT NOT NULL DEFAULT '';
