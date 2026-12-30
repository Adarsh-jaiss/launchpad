-- A workflow association is for filtering only. It never grants dispatch rights.
CREATE TABLE services (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    repo_id bigint NOT NULL REFERENCES repositories(id),
    slug text NOT NULL CHECK (slug ~ '^[a-z][a-z0-9-]{0,62}$'),
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    team text NOT NULL,
    description text NOT NULL,
    directory text NOT NULL,
    dashboard_url text NOT NULL,
    workflow_id bigint,
    archived boolean NOT NULL DEFAULT false,
    revision bigint NOT NULL DEFAULT 1,
    changed_by bigint NOT NULL REFERENCES users(id),
    changed_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (repo_id,slug),
    UNIQUE (repo_id,id),
    FOREIGN KEY (repo_id,workflow_id) REFERENCES workflows(repository_id,github_workflow_id)
);
CREATE TABLE service_environments (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    repo_id bigint NOT NULL,
    service_id bigint NOT NULL,
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    next_sync_at timestamptz NOT NULL DEFAULT now(),
    synced_at timestamptz,
    sync_failure text,
    FOREIGN KEY (repo_id,service_id) REFERENCES services(repo_id,id),
    UNIQUE (repo_id,id)
);
-- An environment alone cannot distinguish two services sharing the same rollout.
CREATE UNIQUE INDEX environment_owner ON service_environments(repo_id,lower(name));
CREATE INDEX environments_due ON service_environments(repo_id,next_sync_at,id);
CREATE TABLE github_deployments (
    repo_id bigint NOT NULL,
    environment_id bigint NOT NULL,
    deployment_id bigint NOT NULL,
    sha text NOT NULL,
    git_ref text NOT NULL,
    actor text NOT NULL,
    created_at timestamptz NOT NULL,
    status_id bigint NOT NULL,
    state text NOT NULL,
    reported_at timestamptz,
    PRIMARY KEY (repo_id,deployment_id),
    FOREIGN KEY (repo_id,environment_id) REFERENCES service_environments(repo_id,id)
);
CREATE INDEX deployments_history ON github_deployments(environment_id,created_at DESC,deployment_id DESC);
CREATE INDEX runs_by_workflow ON workflow_runs(repository_id,workflow_id,created_at DESC,github_run_id DESC,attempt DESC);

CREATE FUNCTION record_service_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO audit_logs(actor_id,action,target,outcome)
    VALUES(NEW.changed_by, CASE
      WHEN TG_OP='INSERT' THEN 'service.register'
      WHEN NEW.archived THEN 'service.archive'
      WHEN OLD.archived THEN 'service.reactivate'
      ELSE 'service.update' END,
      NEW.repo_id || '/' || NEW.id || '/' || NEW.revision,'succeeded');
    RETURN NULL;
END; $$;
CREATE TRIGGER audit_service AFTER INSERT OR UPDATE ON services
FOR EACH ROW EXECUTE FUNCTION record_service_change();
