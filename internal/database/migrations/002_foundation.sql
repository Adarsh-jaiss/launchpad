-- One installation per dedicated database. Changing tenants requires a new DB.
CREATE TABLE organizations (
    id bigint PRIMARY KEY,
    login text NOT NULL,
    installation_id bigint NOT NULL UNIQUE,
    singleton boolean NOT NULL UNIQUE DEFAULT true CHECK (singleton),
    last_sync_at timestamptz,
    sync_error text
);

-- Bind by immutable GitHub ID so an administrator can grant access before first login.
CREATE TABLE role_bindings (
    github_user_id bigint PRIMARY KEY CHECK (github_user_id > 0),
    role text NOT NULL CHECK (role IN ('viewer','developer','production_operator','admin'))
);

CREATE TABLE audit_logs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_id bigint,
    source text NOT NULL DEFAULT 'platform',
    action text NOT NULL,
    target text NOT NULL,
    request_id uuid NOT NULL DEFAULT gen_random_uuid(),
    outcome text NOT NULL CHECK (outcome IN ('requested','succeeded','denied','failed')),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_by_time ON audit_logs(created_at DESC);
CREATE INDEX audit_by_actor ON audit_logs(actor_id, created_at DESC);
REVOKE UPDATE, DELETE, TRUNCATE ON audit_logs FROM PUBLIC;

CREATE FUNCTION record_role_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO audit_logs(source,action,target,outcome)
    VALUES ('database', 'role.' || lower(TG_OP),
        session_user || ':' || coalesce(NEW.github_user_id,OLD.github_user_id) || ':' ||
        coalesce(OLD.role,'none') || '->' || coalesce(NEW.role,'none'), 'succeeded');
    RETURN NULL;
END; $$;
CREATE TRIGGER audit_roles AFTER INSERT OR UPDATE OR DELETE ON role_bindings
FOR EACH ROW EXECUTE FUNCTION record_role_change();

CREATE TABLE repositories (
    id bigint PRIMARY KEY,
    organization_id bigint NOT NULL REFERENCES organizations(id),
    name text NOT NULL,
    default_branch text NOT NULL,
    visibility text NOT NULL,
    archived boolean NOT NULL,
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    installed boolean NOT NULL DEFAULT true
);

CREATE TABLE workflow_runs (
    repository_id bigint NOT NULL REFERENCES repositories(id),
    github_run_id bigint NOT NULL,
    attempt integer NOT NULL CHECK (attempt > 0),
    workflow_id bigint NOT NULL,
    workflow_name text NOT NULL,
    run_number integer NOT NULL,
    title text NOT NULL,
    branch text NOT NULL,
    sha text NOT NULL,
    actor text NOT NULL,
    triggering_actor text NOT NULL,
    event text NOT NULL,
    status text NOT NULL CHECK(status IN ('queued','waiting','in_progress','completed','pending','requested','unknown')),
    conclusion text NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (github_run_id, attempt)
);
CREATE INDEX runs_by_repo ON workflow_runs(repository_id,created_at DESC);
CREATE INDEX runs_by_time ON workflow_runs(created_at DESC,github_run_id DESC,attempt DESC);

-- The delivery itself is the durable job. Processing only performs local SQL.
CREATE TABLE webhook_events (
    delivery_id text PRIMARY KEY,
    event_type text NOT NULL,
    payload bytea NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','processed','failed')),
    attempts integer NOT NULL DEFAULT 0,
    received_at timestamptz NOT NULL DEFAULT now(),
    available_at timestamptz NOT NULL DEFAULT now(),
    processed_at timestamptz,
    last_error text
);
CREATE INDEX webhook_pending ON webhook_events(available_at) WHERE state='pending';

CREATE FUNCTION record_session_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO audit_logs(actor_id,action,target,outcome)
    VALUES (coalesce(NEW.user_id,OLD.user_id),
        CASE WHEN TG_OP='INSERT' THEN 'sign_in' ELSE 'session_removed' END,
        'session','succeeded');
    RETURN NULL;
END; $$;
CREATE TRIGGER audit_sessions AFTER INSERT OR DELETE ON sessions
FOR EACH ROW EXECUTE FUNCTION record_session_change();

CREATE TABLE workflows (
    repository_id bigint NOT NULL REFERENCES repositories(id),
    github_workflow_id bigint NOT NULL,
    name text NOT NULL,
    path text NOT NULL,
    state text NOT NULL,
    PRIMARY KEY (repository_id,github_workflow_id)
);

-- Used only for SSE invalidation. No repository data is sent in an event.
CREATE FUNCTION mark_pipeline_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE repositories SET changed_at=clock_timestamp() WHERE id=NEW.repository_id;
    RETURN NULL;
END; $$;
CREATE TRIGGER pipeline_changed AFTER INSERT OR UPDATE ON workflow_runs
FOR EACH ROW EXECUTE FUNCTION mark_pipeline_change();
