ALTER TABLE repositories ADD COLUMN owner_login text;
ALTER TABLE tracked_repos
    ADD COLUMN next_sync_at timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN synced_at timestamptz,
    ADD COLUMN backfilled_at timestamptz,
    ADD COLUMN sync_failure text;
CREATE INDEX connections_due ON tracked_repos(next_sync_at) WHERE github_repo_id IS NOT NULL;

CREATE FUNCTION record_connection_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO audit_logs(actor_id,action,target,outcome)
    VALUES (coalesce(NEW.user_id,OLD.user_id),
        CASE WHEN TG_OP='INSERT' THEN 'repository.connect' ELSE 'repository.disconnect' END,
        coalesce(NEW.github_repo_id,OLD.github_repo_id,0)::text,'succeeded');
    RETURN NULL;
END; $$;
CREATE TRIGGER audit_connections AFTER INSERT OR DELETE ON tracked_repos
FOR EACH ROW EXECUTE FUNCTION record_connection_change();
