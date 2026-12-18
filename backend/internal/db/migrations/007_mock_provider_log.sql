-- What the mock SMS / WhatsApp / email provider actually accepted.
-- A real provider is a separate system: it remembers idempotency keys across
-- our restarts. Keeping the mock's memory here (not in process memory) lets
-- the restart test check "no one gets a duplicate message" against what was
-- really handed to the provider, not just our own outbox.
CREATE TABLE mock_provider_messages (
    id              BIGSERIAL PRIMARY KEY,
    idempotency_key TEXT NOT NULL UNIQUE,
    channel         TEXT NOT NULL,
    to_address      TEXT NOT NULL,
    body            TEXT NOT NULL,
    accepted_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
