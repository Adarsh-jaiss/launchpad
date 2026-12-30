-- Connections can be created before the first background projection.
-- Preserve stable GitHub identities even after a repository is disconnected.
CREATE TABLE workflow_policies (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    repo_id bigint NOT NULL CHECK (repo_id > 0),
    workflow_id bigint NOT NULL CHECK (workflow_id > 0),
    full_name text NOT NULL,
    branch text NOT NULL,
    path text NOT NULL,
    blob text NOT NULL,
    kind text NOT NULL CHECK(kind IN ('ci','restricted','migration')),
    approved_by bigint NOT NULL REFERENCES users(id),
    approved_at timestamptz NOT NULL DEFAULT now(),
    revoked_by bigint REFERENCES users(id),
    revoked_at timestamptz
);
CREATE UNIQUE INDEX approved_workflow ON workflow_policies(repo_id,workflow_id) WHERE revoked_at IS NULL;
CREATE FUNCTION record_workflow_policy() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO audit_logs(actor_id,action,target,request_id,outcome)
    VALUES (coalesce(NEW.revoked_by,NEW.approved_by),
      CASE WHEN NEW.revoked_at IS NULL THEN 'workflow.approve' ELSE 'workflow.revoke' END,
      NEW.repo_id || '/' || NEW.workflow_id || '/' || NEW.kind,NEW.id,'succeeded');
    RETURN NULL;
END; $$;
CREATE TRIGGER audit_policy AFTER INSERT OR UPDATE ON workflow_policies
FOR EACH ROW EXECUTE FUNCTION record_workflow_policy();

CREATE TABLE action_requests (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_id bigint NOT NULL REFERENCES users(id),
    connection_id bigint NOT NULL,
    repo_id bigint NOT NULL,
    workflow_id bigint NOT NULL,
    policy_id uuid NOT NULL REFERENCES workflow_policies(id),
    client_key text NOT NULL,
    action text NOT NULL CHECK (action IN ('dispatch','rerun','failed','cancel','plan','apply')),
    head_sha text NOT NULL,
    command jsonb NOT NULL,
    plan_id uuid UNIQUE REFERENCES action_requests(id),
    state text NOT NULL DEFAULT 'queued' CHECK (state IN
       ('queued','sending','accepted','running','succeeded','failed','cancelled','unknown','denied')),
    github_run_id bigint NOT NULL DEFAULT 0,
    attempt integer NOT NULL DEFAULT 0,
    detail text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    check_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (actor_id,repo_id,client_key),
    CHECK ((action='apply')=(plan_id IS NOT NULL))
);
CREATE UNIQUE INDEX active_workflow ON action_requests(repo_id,workflow_id)
    WHERE action<>'cancel' AND state IN ('queued','sending','accepted','running','unknown');
CREATE UNIQUE INDEX active_cancel ON action_requests(repo_id,github_run_id)
    WHERE action='cancel' AND state IN ('queued','sending','accepted','running','unknown');
CREATE UNIQUE INDEX active_migration ON action_requests(repo_id)
    WHERE action IN ('plan','apply') AND state IN ('queued','sending','accepted','running','unknown');
CREATE INDEX actions_due ON action_requests(check_at) WHERE state IN ('queued','sending','accepted','running');
CREATE INDEX actions_history ON action_requests(repo_id,workflow_id,created_at DESC);
CREATE FUNCTION record_action_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' AND OLD.state=NEW.state THEN RETURN NULL; END IF;
    INSERT INTO audit_logs(actor_id,action,target,request_id,outcome)
      VALUES(NEW.actor_id,'actions.' || NEW.action || '.' || NEW.state,
        NEW.repo_id || '/' || NEW.workflow_id || '/' || NEW.github_run_id,NEW.id,
        CASE WHEN NEW.state IN ('failed','unknown','cancelled') THEN 'failed'
             WHEN NEW.state IN ('succeeded','denied') THEN NEW.state ELSE 'requested' END);
    RETURN NULL;
END; $$;
CREATE TRIGGER audit_action AFTER INSERT OR UPDATE OF state ON action_requests
FOR EACH ROW EXECUTE FUNCTION record_action_change();
