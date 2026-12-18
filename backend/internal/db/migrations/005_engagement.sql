-- Stage 6: daily study log and the nudge / escalation ladder around it.

-- One row per student per IST calendar day. The primary key makes a second
-- submission on the same day an update, not a new row.
CREATE TABLE study_logs (
    student_id UUID NOT NULL REFERENCES students(id),
    log_date   DATE NOT NULL,
    minutes    INT NOT NULL CHECK (minutes > 0 AND minutes <= 1440),
    note       TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (student_id, log_date)
);

-- Ladder for a missed daily log:
--   day 1: nudge the student at study_nudge_at;
--   still missing parent_nudge_delay_minutes later and missed >= parent_nudge_after_missed_days: nudge the parent;
--   missed = inactivity_escalate_after_days (and every multiple of it): escalate to the CRO with context.
INSERT INTO settings (key, value) VALUES
    ('study_nudge_at', '"17:00"'),
    ('parent_nudge_delay_minutes', '120'),
    ('parent_nudge_after_missed_days', '2'),
    ('inactivity_escalate_after_days', '3');

INSERT INTO message_templates (key, body) VALUES
    ('study_log_nudge_student', 'Hi {{student_name}}, you have not logged today''s study yet. Takes 30 seconds: {{link}}'),
    ('study_log_nudge_parent', 'Hi {{parent_name}}, {{student_name}} has not logged study for {{missed_days}} day(s) in a row. A gentle reminder from you helps!'),
    ('cro_inactivity', 'Inactivity: {{student_name}} has not logged study for {{missed_days}} days (last log: {{last_log}}). Student and parent were nudged. Please call {{parent_name}} on {{parent_phone}}.');
