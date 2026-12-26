-- +goose Up
-- Where to reach the driver app when it isn't open (docs/migration.md,
-- phase 3, M5): the address Expo's push service gave each phone. The notify
-- module owns it. A phone has one, which moves to whoever signs in on it.
CREATE TABLE IF NOT EXISTS push_tokens (
    token text NOT NULL,
    tenant_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    -- The sign-in it was registered with: when that ends, so does the
    -- token. No reference, since a session is the identity module's.
    session_id uuid NOT NULL,
    device_id text NOT NULL,
    platform text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    -- The oldest push Expo hasn't yet been asked about: whether the phone
    -- still has the app is known only some minutes after a push is sent.
    ticket_id text,
    ticket_at timestamptz,
    CONSTRAINT push_tokens_pkey PRIMARY KEY (token),
    CONSTRAINT push_tokens_driver_id_fkey FOREIGN KEY (tenant_id, driver_id) REFERENCES users (tenant_id, id) ON DELETE CASCADE,
    CONSTRAINT push_tokens_platform_check CHECK (platform IN ('android', 'ios'))
);
CREATE INDEX IF NOT EXISTS idx_push_tokens_driver ON push_tokens (driver_id);
CREATE INDEX IF NOT EXISTS idx_push_tokens_ticket ON push_tokens (ticket_at) WHERE ticket_id IS NOT NULL;

-- +goose Down
DROP TABLE IF EXISTS push_tokens;
