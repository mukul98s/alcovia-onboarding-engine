-- Stage 4: parent form answers and app-install messaging.

CREATE TABLE parent_forms (
    student_id   UUID PRIMARY KEY REFERENCES students(id),
    data         JSONB NOT NULL,
    submitted_at TIMESTAMPTZ NOT NULL
);

UPDATE message_templates
SET body = 'Hi {{parent_name}}, thanks for completing the form! Download the Alcovia app for {{student_name}}: {{link}} (log in with the registered mobile number).'
WHERE key = 'app_download';

UPDATE message_templates
SET body = 'Reminder: {{student_name}} has not logged in to the Alcovia app yet. Download it here: {{link}}'
WHERE key = 'app_install_reminder';

INSERT INTO message_templates (key, body) VALUES
    ('app_download_student', 'Hi {{student_name}}, welcome to Alcovia! Download the app: {{link}} and log in with this mobile number.'),
    ('app_install_reminder_student', 'Hi {{student_name}}, you have not logged in to the Alcovia app yet. Download it here: {{link}}'),
    ('cro_app_reminder', '{{student_name}} has not logged in to the Alcovia app yet (reminder {{n}}).');
