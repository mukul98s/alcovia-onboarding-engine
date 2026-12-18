-- Admin overrides (pause / resume / resend / resolve) and the "needs attention" list.

ALTER TABLE students
    ADD COLUMN paused_at            TIMESTAMPTZ,
    ADD COLUMN paused_reason        TEXT,
    -- "Mark resolved": issues from before this moment are hidden from the
    -- needs-attention list; anything new shows up again.
    ADD COLUMN attention_cleared_at TIMESTAMPTZ;

-- Audit trail of every manual action, shown on the student page.
CREATE TABLE admin_actions (
    id         BIGSERIAL PRIMARY KEY,
    student_id UUID NOT NULL REFERENCES students(id),
    action     TEXT NOT NULL,
    detail     TEXT NOT NULL DEFAULT '',
    actor      TEXT NOT NULL DEFAULT 'admin',
    created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX admin_actions_student_idx ON admin_actions (student_id, created_at);

-- A student outside the active stage this long without progress is "stuck".
INSERT INTO settings (key, value) VALUES ('stuck_after_hours', '48');
