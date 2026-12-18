-- Delivery tracking, settings cleanup and seed CROs for Stages 1-3.

-- Per-row delivery state so a channel attempt can be retried in place and
-- permanent failures (invalid number, bounced email) are distinguishable
-- from transient ones (provider outage).
ALTER TABLE notifications
    ADD COLUMN attempts          INT NOT NULL DEFAULT 0,
    ADD COLUMN permanent_failure BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN provider_ref      TEXT,
    ADD COLUMN updated_at        TIMESTAMPTZ;

-- A payment we could not turn into a student (e.g. missing parent details)
-- is kept and surfaced in "needs attention" instead of being dropped.
ALTER TABLE webhook_events ADD COLUMN error TEXT;

-- The CRO is copied on every reminder, so a separate mid-way escalation is
-- noise. One threshold (max_reminders) decides when to stop and hand over.
DELETE FROM settings WHERE key IN ('escalate_after_reminders', 'channel_order');
-- Order in which phone channels are tried; the next one is the fallback.
INSERT INTO settings (key, value) VALUES ('phone_channels', '["whatsapp", "sms"]');

UPDATE message_templates
SET body = 'Escalation: {{student_name}} needs a personal call. {{reason}} Parent: {{parent_name}}, {{parent_phone}}, {{parent_email}}.'
WHERE key = 'cro_escalation';

INSERT INTO cros (name, phone, email) VALUES
    ('Asha Rao', '+919800000001', 'asha@alcovia.test'),
    ('Rohan Mehta', '+919800000002', 'rohan@alcovia.test');
