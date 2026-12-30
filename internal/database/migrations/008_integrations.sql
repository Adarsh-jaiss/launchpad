-- A verified account is the per-user Cloudflare flag. NULL always means off.
ALTER TABLE users ADD COLUMN cloudflare_account text
    CHECK (cloudflare_account ~ '^[0-9a-f]{32}$');
CREATE INDEX rollback_history ON action_requests(repo_id,created_at DESC)
    WHERE action IN ('plan','apply','restore');
