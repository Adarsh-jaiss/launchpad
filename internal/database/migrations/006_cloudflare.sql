ALTER TABLE workflow_policies DROP CONSTRAINT workflow_policies_kind_check,
    ADD COLUMN project jsonb,
    ADD CONSTRAINT workflow_policies_kind_check CHECK (kind IN ('ci','restricted','migration','cloudflare')),
    ADD CONSTRAINT project_required CHECK ((kind='cloudflare')=(project IS NOT NULL));
CREATE UNIQUE INDEX active_project ON workflow_policies(repo_id) WHERE kind='cloudflare' AND revoked_at IS NULL;
ALTER TABLE action_requests DROP CONSTRAINT action_requests_action_check,
    ADD CONSTRAINT action_requests_action_check CHECK (action IN ('dispatch','rerun','failed','cancel','plan','apply','deploy','restore'));
CREATE UNIQUE INDEX staging_changes ON action_requests(repo_id)
    WHERE action IN ('apply','plan','deploy','restore') AND state IN ('queued','sending','accepted','running','unknown');
CREATE TABLE cloudflare_releases (
    request_id uuid PRIMARY KEY REFERENCES action_requests(id),
    policy_id uuid NOT NULL REFERENCES workflow_policies(id),
    release_id uuid NOT NULL REFERENCES action_requests(id),
    worker_version uuid NOT NULL,
    observed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX observed_releases ON cloudflare_releases(policy_id,observed_at DESC);
ALTER TABLE workflow_policies ADD COLUMN cloud_ready boolean NOT NULL DEFAULT false;

-- Changing the ready flag after the secret upload is not a second approval.
DROP TRIGGER audit_policy ON workflow_policies;
CREATE TRIGGER audit_policy AFTER INSERT OR UPDATE OF revoked_at ON workflow_policies
FOR EACH ROW EXECUTE FUNCTION record_workflow_policy();
