-- Initial schema for the onboarding & engagement engine.
-- All timestamps are timestamptz (stored as UTC); IST conversion happens in Go.

CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- Singleton row holding the simulated-clock offset, so "fast-forward" survives restarts.
CREATE TABLE app_clock (
    id             BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    offset_seconds BIGINT NOT NULL DEFAULT 0
);
INSERT INTO app_clock (id) VALUES (TRUE);

-- Admin-editable configuration (reminder interval, quiet hours, max reminders, escalation...).
CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO settings (key, value) VALUES
    ('reminder_interval_minutes', '240'),
    ('quiet_hours', '{"start": "08:00", "end": "20:00", "timezone": "Asia/Kolkata"}'),
    ('max_reminders', '4'),
    ('escalate_after_reminders', '2'),
    ('onboarding_link_ttl_hours', '72'),
    ('channel_order', '["whatsapp", "sms", "email"]');

CREATE TABLE cros (
    id    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name  TEXT NOT NULL,
    phone TEXT,
    email TEXT
);

-- One row per student. `stage` is the single source of truth shown in the admin panel;
-- it is only ever changed inside a transaction that also writes a stage_events row.
CREATE TABLE students (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name              TEXT NOT NULL,
    phone             TEXT,
    parent_name       TEXT NOT NULL,
    parent_phone      TEXT,
    parent_email      TEXT,
    cro_id            UUID REFERENCES cros(id),
    stage             TEXT NOT NULL,
    stage_entered_at  TIMESTAMPTZ NOT NULL,
    paused            BOOLEAN NOT NULL DEFAULT FALSE,
    escalated         BOOLEAN NOT NULL DEFAULT FALSE,
    -- Where the student came from: ('payment', <gateway payment id>) or ('trial', <admin request id>).
    -- The unique constraint is what makes enrollment idempotent.
    source            TEXT NOT NULL CHECK (source IN ('payment', 'trial')),
    source_ref        TEXT NOT NULL,
    form_completed_at TIMESTAMPTZ,
    first_login_at    TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (source, source_ref)
);
CREATE INDEX students_stage_idx ON students (stage);

-- Audit trail of every stage transition.
CREATE TABLE stage_events (
    id         BIGSERIAL PRIMARY KEY,
    student_id UUID NOT NULL REFERENCES students(id),
    from_stage TEXT,
    to_stage   TEXT NOT NULL,
    reason     TEXT NOT NULL,
    actor      TEXT NOT NULL DEFAULT 'system',
    created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX stage_events_student_idx ON stage_events (student_id, created_at);

-- Raw inbound webhooks, deduplicated by the provider's event id.
CREATE TABLE webhook_events (
    provider    TEXT NOT NULL,
    event_id    TEXT NOT NULL,
    payload     JSONB NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, event_id)
);

-- Parent onboarding links. Only the SHA-256 hash of the token is stored.
CREATE TABLE onboarding_tokens (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    student_id UUID NOT NULL REFERENCES students(id),
    token_hash TEXT NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Durable job queue. Every scheduled action (send link, reminder, escalation, nudge) is a row here,
-- so nothing lives only in memory and a restart loses nothing.
CREATE TABLE jobs (
    id              BIGSERIAL PRIMARY KEY,
    kind            TEXT NOT NULL,
    student_id      UUID REFERENCES students(id),
    payload         JSONB NOT NULL DEFAULT '{}',
    run_at          TIMESTAMPTZ NOT NULL,
    status          TEXT NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending', 'running', 'done', 'failed', 'cancelled')),
    attempts        INT NOT NULL DEFAULT 0,
    max_attempts    INT NOT NULL DEFAULT 5,
    last_error      TEXT,
    -- e.g. "parent_form_reminder:<student_id>:3". Prevents the same job being scheduled twice.
    idempotency_key TEXT NOT NULL UNIQUE,
    locked_at       TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX jobs_due_idx ON jobs (run_at) WHERE status = 'pending';

-- Outbox / notification history. One row per message per channel attempt.
CREATE TABLE notifications (
    id              BIGSERIAL PRIMARY KEY,
    student_id      UUID REFERENCES students(id),
    job_id          BIGINT REFERENCES jobs(id),
    recipient_role  TEXT NOT NULL CHECK (recipient_role IN ('parent', 'student', 'cro')),
    channel         TEXT NOT NULL CHECK (channel IN ('whatsapp', 'sms', 'email')),
    to_address      TEXT NOT NULL,
    template_key    TEXT NOT NULL,
    body            TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'queued'
                    CHECK (status IN ('queued', 'sent', 'delivered', 'failed')),
    error           TEXT,
    -- e.g. "<job idempotency key>:parent:whatsapp". Guarantees a message is never sent twice.
    idempotency_key TEXT NOT NULL UNIQUE,
    created_at      TIMESTAMPTZ NOT NULL,
    sent_at         TIMESTAMPTZ
);
CREATE INDEX notifications_student_idx ON notifications (student_id, created_at);

CREATE TABLE message_templates (
    key        TEXT PRIMARY KEY,
    body       TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO message_templates (key, body) VALUES
    ('parent_form_link', 'Hi {{parent_name}}, welcome to Alcovia! Please complete {{student_name}}''s onboarding form: {{link}}'),
    ('parent_form_reminder', 'Reminder: {{student_name}}''s Alcovia onboarding form is still pending: {{link}}'),
    ('cro_new_student', 'New student {{student_name}} has entered onboarding.'),
    ('cro_form_reminder', '{{student_name}}''s parent has not completed the onboarding form yet (reminder {{n}}).'),
    ('app_download', 'Download the Alcovia app here: {{link}}'),
    ('app_install_reminder', 'Reminder: {{student_name}} has not logged in to the Alcovia app yet: {{link}}'),
    ('cro_escalation', 'Escalation: {{student_name}} is stuck at {{stage}} after {{n}} reminders. Please call the parent.');

-- Adaptive onboarding question tree. show_if is a JSON condition over previous answers,
-- e.g. {"exam_prep": "yes"}. Editable from the admin panel; no deploy needed.
CREATE TABLE questions (
    id       TEXT PRIMARY KEY,
    position INT NOT NULL,
    prompt   TEXT NOT NULL,
    kind     TEXT NOT NULL CHECK (kind IN ('single_choice', 'multi_choice', 'text')),
    options  JSONB NOT NULL DEFAULT '[]',
    show_if  JSONB NOT NULL DEFAULT '{}',
    active   BOOLEAN NOT NULL DEFAULT TRUE
);

CREATE TABLE quiz_answers (
    student_id  UUID NOT NULL REFERENCES students(id),
    question_id TEXT NOT NULL REFERENCES questions(id),
    answer      JSONB NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (student_id, question_id)
);
