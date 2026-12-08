-- A follow-up comes back on the provider the person chose for the turn that set it (an AssistantProvider number; 0 = the
-- panel's default and fallback providers, as before). Without it the follow-up used the default provider even when the chat ran
-- on another one, and failed with provider_unreachable when the default could not be reached.

-- +goose Up
ALTER TABLE assistant_follow_up ADD COLUMN provider INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE assistant_follow_up DROP COLUMN provider;
