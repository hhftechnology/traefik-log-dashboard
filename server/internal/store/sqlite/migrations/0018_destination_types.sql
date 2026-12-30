-- Slack and Apprise destinations (T13.5). SQLite can't change a CHECK in
-- place, and rebuilding the table would cascade to the rules that point
-- at it, so the type column is replaced: a new column with the wider
-- check takes every row's type, the old column goes, and the new one
-- takes its name. The default only satisfies NOT NULL while the column is
-- added; every insert sets the type.

ALTER TABLE alert_destinations ADD COLUMN type_v18 TEXT NOT NULL DEFAULT 'webhook'
  CHECK (type_v18 IN ('discord', 'telegram', 'webhook', 'slack', 'apprise'));
UPDATE alert_destinations SET type_v18 = type;
ALTER TABLE alert_destinations DROP COLUMN type;
ALTER TABLE alert_destinations RENAME COLUMN type_v18 TO type;
