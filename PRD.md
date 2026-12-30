# Samora Deploy — Product Requirements Document

**Version:** 1.0 | **Status:** Proposed for implementation  
**Audience:** Engineering, product and infrastructure teams  
**Product:** Self-hosted internal CI/CD monitoring and deployment control plane

## 1. Product definition

Samora Deploy provides one interface for monitoring Samora's GitHub organization, viewing CI/CD execution, identifying deployed versions and safely restoring previous releases. GitHub Actions remains the execution engine. The existing local Dispatch-derived application is the implementation baseline; extend its existing capabilities rather than recreating working functionality. Use a dedicated PostgreSQL database owned exclusively by Samora Deploy. No Samora business database is required.

### Goals

- View all authorized repositories, workflows, runs, jobs and available logs in one place.
- Know what is actually deployed in each service and environment, who deployed it and whether it is healthy.
- Restore a previously verified release through one explicit rollback action, subject to existing production approvals.
- View GitHub organization members, teams and repository access where permissions permit.
- Maintain an auditable history of operational actions.
- Keep existing CI/CD functional when this platform is offline.

### Non-goals

No custom CI runner, infrastructure provisioning, container registry, secret vault, Git hosting, general-purpose monitoring system, GitHub membership editing or automatic rollback in V1. Do not introduce microservices or a separate message broker unless measured requirements justify them.

### Success criteria

- All configured services and environments have a visible deployment state or an explicit Unknown state.
- 95% of received workflow events appear in the dashboard within 10 seconds under normal operation.
- Authorized engineers can request a rollback from a service page without visiting GitHub manually.
- Every privileged action has an attributable audit record.
- Duplicate webhook deliveries do not duplicate deployments or actions.
- No production deployment is marked healthy solely because a workflow succeeded.

## 2. Users and permissions

| Capability | Viewer | Developer | Production operator | Admin |
|---|---|---|---|---|
| View authorized repos, pipelines, deployments | Yes | Yes | Yes | Yes |
| View logs | Yes | Yes | Yes | Yes |
| Trigger approved staging workflows | No | Yes | Yes | Yes |
| Roll back staging | No | Yes | Yes | Yes |
| Deploy or roll back production | No | No | Yes | Yes |
| Cancel or rerun production workflows | No | No | Yes | Yes |
| Configure services, integrations and roles | No | No | No | Yes |
| View audit records | No | Own actions | Yes | Yes |

All access is scoped to authorized repositories and environments. GitHub team mappings may assign roles; deny access by default. Admin rights do not bypass GitHub environment approvals. Repository access must be checked server-side on every relevant request. Organization membership alone must not expose private repository logs.

## 3. Navigation and user experience

Desktop-first responsive interface with a persistent sidebar: Overview, Services, Deployments, Pipelines, Repositories, People, Activity, Audit Logs, Settings. Global environment and repository filters; search by service, repository, SHA or run ID. Show timestamps in local time with UTC available. Preserve filters in URLs. Use consistent loading, empty, error, permission-denied and stale-data states. Provide links to original GitHub resources. Avoid decorative charts that do not help operational decisions.

## 4. Functional requirements

P0 = release requirement; P1 = subsequent enhancement. Every P0 acceptance criterion must pass before production enablement.

### FR-01 — GitHub organization integration (P0)

Install a GitHub App on the Samora organization with selected or all approved repositories. Store installation ID and organization identity. Authenticate server-to-server using short-lived installation tokens; cache only until expiry. Keep app private key and webhook secret in external secret configuration. Initial synchronization imports repositories, workflow definitions, recent runs, members and teams where available. Support pagination, rate limits, repository additions/removals, installation suspension and manual resync. Show integration health, last successful sync and missing permissions.

**Permissions:** metadata read; contents read where needed; Actions read/write for authorized controls; deployments read and write only if publishing deployment records; environments read; organization members read; checks read if used. Verify exact endpoint permissions against the installed GitHub App and organization policy. Do not request administration or secret-management permissions merely for convenience.

**Acceptance:** private authorized repos appear; uninstalled repos become inaccessible; expired tokens refresh; rate limiting does not cause retry storms; revoked installation disables operations and shows a clear error.

### FR-02 — Authentication and sessions (P0)

GitHub sign-in, organization membership verification, role resolution and secure server-managed sessions. Use OAuth state and PKCE where supported; Secure, HttpOnly, SameSite cookies, CSRF protection and session expiration. Revalidate membership and role mappings periodically and before sensitive operations. Deny outsiders and revoked users. Provide sign-out and admin session revocation. Never expose installation credentials to browsers.

**Acceptance:** outsider denied; removed member loses access; unauthorized direct API calls return 403; expired sessions require sign-in; all actions identify the actual requesting user.

### FR-03 — Overview dashboard (P0)

Show service counts by health, running/failed pipelines, recent deployments, recent rollbacks and pending approvals. Provide a service table with name, environment, current verified release, health, last deployment time, actor and latest workflow state. Clicking a card or row opens the filtered detail page. Display last refresh and stale-data indicator. Separate pipeline failures from runtime health incidents.

**Acceptance:** totals match filtered records; unknown health is not counted as healthy; updates arrive without a full refresh; clicking a failed run opens its details.

### FR-04 — Service registry (P0)

A repository is not necessarily a deployable service. Support multiple services per repository and multiple environments per service. Admins configure service name, slug, description, owning team, repository, optional monorepo path, environment, deploy workflow, rollback workflow, trusted workflow ref, artifact type, infrastructure target, health verification mechanism and observability links. Archive rather than delete historical services. Validate workflow existence and required inputs. Allow read-only registration for services without rollback support.

**Acceptance:** two services in one repository have independent deployment histories; invalid configuration is rejected; archived services cannot trigger new operations; unsupported rollback is clearly disabled.

### FR-05 — Repositories (P0)

List repository name, description, visibility, default branch, last push, archived state, associated services and recent workflow status. Search, filter and sort. Repository detail contains workflows, runs, deployments, contributors and available team access. Link to GitHub. No repository creation/deletion or settings mutation required.

**Acceptance:** only authorized repositories are visible; pagination works; repository rename preserves identity using GitHub numeric ID.

### FR-06 — Pipeline monitoring (P0)

Organization-wide list of GitHub Actions runs with repository, workflow, run number, attempt, branch, event, commit SHA/message, actor, triggering actor, timestamps, duration, status and conclusion. Filters: repository, service, branch, workflow, actor, date and status. Support queued, waiting, in progress, completed and unknown states; distinguish success, failure, cancellation, skipped, timed out and other GitHub conclusions. Run details show job dependency information where available, job status, step status and durations. Do not infer a dependency graph from display order.

Authorized controls: dispatch allowlisted workflows, rerun entire workflow, rerun failed jobs, cancel active run. Validate action eligibility and inputs. Production-related controls require production authorization even when initiated from the generic pipeline page. Disable arbitrary workflow execution if its effects cannot be classified safely. Track attempts separately.

**Acceptance:** failed job is identifiable; reruns preserve prior attempts; cancellation is confirmed by GitHub rather than assumed; workflow dispatch failure is surfaced; duplicate clicks do not create duplicate local requests.

### FR-07 — Workflow logs (P0)

Fetch logs on demand through GitHub APIs. Show job selector, timestamps where available, text search, copy and authorized download. Display unavailable, expired and still-processing states. Do not promise live streaming of GitHub job output; refresh available logs while a run is active. Provide original GitHub link. Escape untrusted log content; do not render HTML or execute terminal escape sequences. Avoid persisting raw logs by default; if caching is necessary, use bounded short-lived storage and repository-scoped authorization. Never log credentials or signed download URLs.

**Acceptance:** authorized users can inspect available failed-job logs; unauthorized access denied; expired logs have an explanatory state; large logs do not freeze the UI.

### FR-08 — Deployment management (P0)

Display service/environment deployment history with release ID, full commit SHA, immutable artifact identifier, configuration or deployment-spec reference, workflow run/attempt, actor, timestamps, status, health and source. Track deploy requests separately from actual deployments. Support deployments initiated outside Samora Deploy via GitHub deployment events and explicit workflow reporting. A successful CI run alone does not create a verified active deployment. Support manually initiated deployment through allowlisted workflows with validated release and environment inputs.

Deployment lifecycle: requested → dispatching → queued → running → verifying → succeeded/failed/cancelled/unknown. Track active release separately from deployment attempt status. If a rollout partially succeeds or verification is unavailable, show Unknown or Degraded rather than claiming the previous version remains active. Record actual observed release from infrastructure or a trusted deployment verifier.

**Acceptance:** external deployments appear after synchronization; failed build does not change active release; successful verified rollout updates active release; duplicate deployment events do not create duplicates.

### FR-09 — Environment management (P0)

Support configurable environments such as development, staging and production. Each environment has its own current release, history, target, permissions, approval policy and health status. Show staging versus production version differences. Respect GitHub protected environments and required reviewers. No bypass through direct infrastructure calls.

**Acceptance:** staging deployment does not modify production state; production actions require proper role; approval waiting is visible when GitHub exposes it; unknown environment cannot be targeted.

### FR-10 — Release and artifact history (P0)

Store immutable release identity: commit SHA plus image digest (or equivalent immutable provider release ID), artifact location, deployment-spec/config revision, creation time and provenance. Record previously verified deployments and whether their artifacts remain available. Keep release metadata independent of GitHub log retention. Configure artifact retention with the existing registry/provider; the platform must not delete artifacts. A mutable tag or branch alone is insufficient for rollback.

**Acceptance:** releases with identical commits but different artifacts remain distinct; missing artifacts disable rollback; historical release metadata survives expired workflow logs.

### FR-11 — One-click rollback (P0)

From a service/environment page, offer Restore previous verified release and selection of another eligible historical release. Show current and target versions, artifact identity, previous verification time, environment, migration compatibility and any approval requirement. Require explicit confirmation for production and a reason. The confirmation submits one rollback request; no manual Git operations required.

Rollback must redeploy the exact previous artifact and compatible deployment specification using an approved GitHub Actions workflow. Never rebuild an old commit, force-push a branch or automatically reverse database migrations. Record rollback as a new deployment linked to the target and original active release.

```mermaid
flowchart TD
 A[Select previous verified release] --> B[Authorize and validate target]
 B --> C[Check artifact and compatibility]
 C --> D[Acquire service environment operation lock]
 D --> E[Dispatch approved rollback workflow]
 E --> F[GitHub environment approval if required]
 F --> G[Restore immutable release]
 G --> H{Verify actual release and health}
 H -->|Success| I[Record new active deployment]
 H -->|Failure or uncertainty| J[Show failure or unknown state and alert]
```

Validation: target belongs to same service/environment; artifact exists; target was previously verified; current active release matches expected version; no conflicting operation; migration/config compatibility confirmed according to service policy; user authorized. If compatibility is unknown, block normal rollback and require documented manual resolution. Do not silently fall back to another release.

Use a durable request ID and idempotency key. Include request ID in workflow inputs and reporting. If dispatch times out after GitHub may have accepted it, reconcile before retrying; do not blindly dispatch again. Use shared workflow concurrency controls for regular deploys and rollbacks, including external deployment paths. A local lock alone cannot prevent outside deployments. Verify GitHub concurrency behavior and do not rely on it as a durable FIFO queue.

**Acceptance:** exact previous artifact restored without rebuild; double click creates one request; concurrent conflicting operation rejected; unauthorized user denied; missing artifact blocked; stale current version rejected; failed health check never reported as success; rollback remains visible after backend restart; database compatibility warning enforced.

### FR-12 — GitHub people and teams (P0)

Read-only organization directory with login, avatar, membership role/status where exposed, teams, repository access where available and recent attributable deployment/workflow activity. Team detail shows members and repositories. Distinguish organization membership from contribution history and platform role. Do not infer employment, productivity or access from commit counts. External collaborators and pending invitations are shown only if API permissions allow. Mark unavailable fields explicitly.

**Acceptance:** member and team changes synchronize; removed users lose platform access; missing API permission does not fabricate access information.

### FR-13 — Audit logs and activity (P0)

Append-only application audit records for sign-in outcomes, workflow actions, deployments, rollbacks, role changes, service settings and integration changes. Record actor ID, action, target, environment, request ID, timestamp, outcome and sanitized before/after values. Record both requested and final outcomes. Distinguish GitHub-originated events from platform-originated actions. Filter and export authorized records. Never store secrets or raw tokens. Restrict database update/delete privileges for audit records; retention deletions use controlled maintenance.

**Acceptance:** every privileged request has an audit entry even when rejected; ordinary users cannot alter audit history; exports respect scope.

### FR-14 — Webhooks and synchronization (P0)

Subscribe to supported workflow_run, workflow_job, deployment, deployment_status, repository, membership, member, team and installation events as applicable. Verify HMAC-SHA256 signature over raw body using constant-time comparison. Limit body size. Persist delivery ID and payload before acknowledging; unique delivery ID deduplicates retries. Process asynchronously using durable PostgreSQL jobs. Handle out-of-order events by reconciling authoritative state and preserving terminal outcomes. Use exponential backoff, bounded retries and failed-event inspection/replay. Periodic reconciliation recovers missed events; GitHub does not guarantee automatic redelivery of failed webhooks. Initial backfill default 30 days, configurable. Reconcile active runs more frequently than repository metadata. Respect rate limits and Retry-After.

**Acceptance:** invalid signature rejected; duplicate delivery harmless; worker restart resumes work; missed events recovered; late queued event cannot overwrite a completed run.

### FR-15 — Settings and administration (P0)

Configure GitHub integration status, role mappings, services, environments, workflow allowlists, sync intervals, retention, health checks and notification destinations. Show operational diagnostics: last sync, queue backlog, failed events and rate-limit status. Secrets remain externally managed and masked. Audit configuration changes. Preserve existing baseline features only if they satisfy these security requirements; disable unnecessary secret-management or unrestricted execution features.

**Acceptance:** invalid configuration rejected; changes audited; sensitive values never returned in API responses; manual resync is authorized and rate limited.

### FR-16 — Health and observability (P1; basic rollback verification is P0)

Support trusted deployment verifier results and optional read-only provider integrations. Display Healthy, Degraded, Unhealthy, Unknown and Stale. Record last observation and observed release. Add links to Datadog, CloudWatch or existing dashboards. Optional health polling must use admin-configured allowlisted destinations with SSRF protection, timeouts and bounded concurrency. Do not build a full metrics platform.

### FR-17 — Notifications (P1)

Slack/email notifications for deployment success/failure, rollback requested/completed/failed, prolonged pipeline failure and integration problems. Configure per service/environment and severity. Deduplicate, retry with backoff and include links to details. Do not include raw logs or secrets. Notification failure must not change deployment outcome.

### FR-18 — Release comparison (P1)

Compare two releases by commit range, changed files, pull requests and contributors where GitHub can resolve them. Show artifact/config differences and links to GitHub compare. Handle divergent history and truncated results explicitly. Never claim commit differences capture every runtime configuration change.

### FR-19 — CI/CD analytics (P1)

Show run count, success rate, median and p95 duration, queue duration, frequently failing workflows, deployment frequency and rollback frequency. Filters by repository, environment and date. Separate cancelled/skipped runs from failures and document denominators. Do not treat commit counts as engineer performance. DORA change failure rate and recovery time require reliable incident linkage and are not V1 requirements.

### FR-20 — Approvals and deployment freezes (P1)

Display existing GitHub approval states in P0. P1 adds configurable platform-side freeze windows and optional additional approvals. Enforce restrictions in shared deployment workflows if they must apply to deployments initiated outside the platform. Never replace or bypass GitHub environment rules.

## 5. Architecture

```mermaid
flowchart TD
 U[Samora engineers] --> UI[Existing web UI extended for Samora]
 UI --> API[Go application: REST and SSE]
 API --> DB[(Dedicated PostgreSQL)]
 API --> GH[GitHub App and GitHub API]
 GH --> WH[Signed webhook endpoint]
 WH --> DB
 DB --> W[Durable background workers]
 W --> GH
 GH --> GA[GitHub Actions workflows]
 GA --> INF[Existing deployment infrastructure]
 GA --> R[Authenticated deployment reporting]
 R --> API
 W --> API
```

Retain the existing application architecture and UI stack unless a documented gap requires change. Use one deployable application with logical modules for auth, GitHub integration, pipelines, releases, deployments, audit, workers and settings. PostgreSQL handles persistence, durable work and operation coordination. SSE provides status updates; reconnect with a fresh snapshot if events were missed. Existing GitHub workflows remain independently executable. No direct cloud write access is required for the platform in V1.

## 6. Dedicated database design

Provision a separate PostgreSQL database, dedicated credentials, migrations, backups and restore procedures. Do not share Samora application schemas or credentials. Use existing local application's tables where suitable; the following is a logical target model, not an instruction to duplicate existing entities.

| Entity | Key fields and purpose |
|---|---|
| organizations | id, github_org_id unique, login, installation_id, sync_state |
| users | id, github_user_id unique, login, avatar_url, last_verified_at, active |
| teams | id, organization_id, github_team_id unique, slug, name |
| team_members | team_id, user_id, membership_role; composite unique |
| role_bindings | principal_type/id, role, repository/environment scope |
| repositories | id, organization_id, github_repo_id unique, name, default_branch, visibility, archived_at |
| repository_access | repository_id, principal, permission, observed_at |
| services | id, repository_id, slug unique, name, owner_team_id, archived_at |
| service_environments | id, service_id, name, target_ref, workflow refs, policy; unique(service_id,name) |
| workflows | id, repository_id, github_workflow_id, path, state; unique(repository_id,github_workflow_id) |
| workflow_runs | id, workflow_id, github_run_id, attempt, SHA, actor, status, conclusion, timestamps; unique(github_run_id,attempt) |
| workflow_jobs | id, run_id, github_job_id unique, name, status, conclusion, timestamps |
| workflow_steps | job_id, step_number, name, status, conclusion, timestamps; composite unique |
| releases | id, service_id, commit_sha, immutable_artifact_ref, spec_revision, provenance, created_at |
| deployment_requests | id, environment_id, action, actor_id, target_release_id, expected_active_deployment_id, idempotency_key, state, correlation_id, reason, timestamps |
| deployments | id, environment_id, release_id, request_id nullable, run_id nullable, external_deployment_id, rollback_target_id nullable, status, verification_state, timestamps |
| environment_state | environment_id primary key, active_deployment_id nullable, observed_release_id nullable, health, observed_at, version |
| health_observations | id, environment_id, deployment_id, observed_release, state, source, observed_at |
| webhook_events | delivery_id unique, event_type, payload, state, attempts, received_at, processed_at, error |
| background_jobs | id, type, payload, state, available_at, attempts, lease_until, last_error |
| audit_logs | id, actor_id nullable, source, action, target, request_id, outcome, sanitized_metadata, created_at |
| sync_state | resource_type, scope, cursor, last_success_at, last_error |
| notification_rules | id, scope, event_types, destination_ref, enabled (P1) |

Use foreign keys, UTC timestamptz, explicit status constraints and indexes for repository/run time, environment/deployment time, job availability, audit time and actor. Enforce idempotency per operation scope. Use transactional row locking or a unique active-operation constraint for conflicting deployment requests. Use an outbox or transactional job insertion so accepted operations cannot disappear between database commit and worker scheduling. Never hold database transactions open during GitHub network calls. Retain historical identities when repositories or users are removed.

```mermaid
erDiagram
 ORGANIZATIONS ||--o{ REPOSITORIES : owns
 REPOSITORIES ||--o{ SERVICES : contains
 REPOSITORIES ||--o{ WORKFLOWS : defines
 WORKFLOWS ||--o{ WORKFLOW_RUNS : executes
 WORKFLOW_RUNS ||--o{ WORKFLOW_JOBS : contains
 WORKFLOW_JOBS ||--o{ WORKFLOW_STEPS : contains
 SERVICES ||--o{ SERVICE_ENVIRONMENTS : targets
 SERVICES ||--o{ RELEASES : produces
 SERVICE_ENVIRONMENTS ||--o{ DEPLOYMENT_REQUESTS : receives
 SERVICE_ENVIRONMENTS ||--o{ DEPLOYMENTS : records
 RELEASES ||--o{ DEPLOYMENTS : uses
 SERVICE_ENVIRONMENTS ||--|| ENVIRONMENT_STATE : tracks
 USERS ||--o{ DEPLOYMENT_REQUESTS : requests
 USERS ||--o{ AUDIT_LOGS : attributed
```

## 7. API contract

Reuse compatible existing routes; these are proposed logical endpoints. All endpoints require authentication except sign-in callbacks, signed webhooks and minimal health probes. List endpoints support cursor pagination and validated filters.

| Method | Path | Purpose |
|---|---|---|
| GET | /api/v1/me | Identity and effective permissions |
| GET | /api/v1/overview | Dashboard summary |
| GET | /api/v1/repositories | Repository list |
| GET | /api/v1/repositories/{id} | Repository details |
| GET/POST | /api/v1/services | List/create services |
| GET/PATCH | /api/v1/services/{id} | Read/update service |
| GET/POST | /api/v1/services/{id}/environments | List/configure environments |
| GET | /api/v1/environments/{id} | Current state and health |
| GET | /api/v1/environments/{id}/deployments | Deployment history |
| GET | /api/v1/environments/{id}/rollback-targets | Eligible releases and reasons |
| POST | /api/v1/environments/{id}/deploy | Request deployment |
| POST | /api/v1/environments/{id}/rollback | Request rollback |
| GET | /api/v1/deployment-requests/{id} | Operation status |
| GET | /api/v1/pipelines | Workflow runs |
| GET | /api/v1/pipelines/{id} | Run details and attempts |
| GET | /api/v1/pipelines/{id}/jobs | Jobs and steps |
| GET | /api/v1/jobs/{id}/logs | Authorized logs |
| POST | /api/v1/pipelines/{id}/rerun | Rerun eligible workflow |
| POST | /api/v1/pipelines/{id}/cancel | Cancel eligible workflow |
| POST | /api/v1/workflows/{id}/dispatch | Dispatch allowlisted workflow |
| GET | /api/v1/members | Organization directory |
| GET | /api/v1/teams | Teams and available access |
| GET | /api/v1/audit-logs | Scoped audit records |
| GET | /api/v1/events | Authorized SSE updates |
| POST | /api/v1/webhooks/github | Signed webhook ingestion |
| POST | /api/v1/deployment-reports | Authenticated workflow reporting |
| POST | /api/v1/admin/sync | Request reconciliation |

Rollback request example:

```json
{
  "target_deployment_id": "dep_103",
  "expected_active_deployment_id": "dep_104",
  "reason": "Regression after latest release"
}
```

Require Idempotency-Key header for mutations that trigger execution. Return HTTP 202 with request ID and status URL for accepted asynchronous operations. Use 403 for authorization failure, 409 for conflicts/stale versions, 422 for invalid targets and 503 for unavailable dependencies when acceptance is impossible. Return stable error codes, safe messages and request IDs. Never return success merely because dispatch was accepted.

## 8. GitHub Actions integration contract

Each onboarded service must provide a documented deploy and rollback workflow (or a shared parameterized workflow). Use a trusted protected workflow ref and validate inputs. Required inputs: service identifier where needed, environment, immutable release/artifact reference, request ID and deployment specification reference where applicable. Use existing cloud authentication, preferably short-lived OIDC credentials. Apply the same concurrency scope to deploy and rollback for a service/environment. Use GitHub environment protection. Pin third-party actions according to organizational security policy.

Workflow stages: validate inputs → verify artifact → deploy → wait for rollout → verify observed version → verify health → report outcome. Regular deployments additionally build and publish immutable artifacts before deployment. Reporting must identify repository, workflow run/attempt, request ID if present, service/environment, artifact, actual observed version and verification result. Authenticate reports using verified GitHub Actions OIDC identity or an equivalently scoped short-lived mechanism; validate issuer, audience, repository, workflow and environment claims as applicable. Reject replay and unauthorized cross-service reports. Reconcile final GitHub run status independently because a reporting step may never execute.

Provider-specific deployment commands are intentionally unspecified until actual Samora workflows are inspected. ECS may restore a task definition revision, Kubernetes a pinned image and manifest revision, and VM deployments a pinned image and compatible compose configuration. These are examples, not assumptions about current infrastructure.

## 9. Non-functional requirements

| Area | Requirement |
|---|---|
| Performance | Cached list/dashboard API p95 under 500 ms at initial target of 20 concurrent engineers and 100 repositories; external log retrieval excluded. Validate with load tests. |
| Freshness | Received event to visible update p95 under 10 seconds; show stale data when reconciliation fails. |
| Reliability | Durable requests and events survive process restarts; bounded worker concurrency and retries. |
| Availability | Initial target 99.5% monthly; CI/CD remains independent of platform availability. |
| Security | TLS, least privilege, CSRF protection, secure sessions, input validation, rate limiting, webhook verification and scoped authorization. |
| Privacy | No business/customer records; minimize GitHub identity and log data. |
| Accessibility | Keyboard navigation, visible focus, readable contrast, status labels not color alone. |
| Maintainability | Modular code, versioned migrations, documented integration contracts and automated tests. |
| Backup | Proposed daily encrypted DB backups, RPO 24h and RTO 4h; validate restore before production. |
| Retention | Proposed: webhook payloads 30 days, run metadata 180 days, audit 365 days, deployment/release metadata retained while operationally needed. Configurable and subject to company policy. |

## 10. Platform operations and security

Expose liveness and readiness endpoints; readiness checks database and migration compatibility, not every external GitHub dependency. Structured logs include correlation IDs, not credentials. Metrics: HTTP latency/error rate, webhook ingestion failures, event lag, queue depth/oldest age, GitHub API errors/rate limits, dispatch failures, deployment verification failures and SSE connections. Integrate existing monitoring. Graceful shutdown stops new work, drains bounded in-flight operations and releases leases safely. Restrict administrative access; encrypt backups and protect private keys. Review existing baseline routes for authorization gaps before exposing them. Prevent SSRF, XSS in logs, injection via workflow inputs, open redirects and cross-repository access. Never pass arbitrary shell commands from UI input.

## 11. Testing and release gates

| Test area | Required scenarios |
|---|---|
| Authentication | outsider, expired session, removed member, role change |
| Authorization | cross-repo access, staging-only user targeting prod, generic workflow bypass |
| Webhooks | invalid signature, duplicate, out-of-order, missed event, malformed payload |
| GitHub API | pagination, token expiry, 403/429, timeout, installation revoked |
| Deployment | external deploy, failed build, partial rollout, missing report, stale observed version |
| Rollback | valid target, missing artifact, incompatible migration, duplicate request, concurrent deploy, stale target, failed verification |
| Recovery | crash before/after dispatch, worker lease expiry, database restart, SSE reconnect |
| UI | loading, empty, error, unknown health, approval waiting, large logs |
| Audit | actor attribution, denied action, final outcome, secret redaction |
| Operations | backup restore, migration upgrade, platform outage while GitHub deploys |

Use unit tests for state transitions and policy checks; integration tests with PostgreSQL and mocked GitHub responses; end-to-end tests against a non-production repository and staging service. Production rollback must remain disabled until an actual staging rollback restores the exact artifact and passes health verification.

## 12. Implementation plan

1. **Baseline assessment:** inventory existing local code, routes, UI, auth, schema and integrations. Map each requirement to reuse, modify or implement. Disable unsafe or unnecessary existing features. Establish dedicated database and migration strategy.
2. **Foundation:** GitHub App installation, authentication, RBAC, repository/team synchronization, webhook ingestion and durable workers.
3. **Read-only monitoring:** overview, repositories, pipelines, jobs, logs, members, SSE and reconciliation.
4. **Service and release registry:** configure environments, immutable artifact metadata, external deployment reporting and observed active versions.
5. **Controlled execution:** allowlisted dispatch, rerun/cancel, operation tracking, audit and production permissions.
6. **Rollback:** implement workflow contract for one staging service, test failure modes, then onboard remaining services individually.
7. **Production readiness:** security review, load tests, backup restore, operational runbook, feature flags and staged rollout.
8. **P1 enhancements:** notifications, richer health, comparisons, analytics and optional approval/freeze controls.

## 13. Definition of done

All P0 acceptance criteria pass; dedicated DB and backups verified; GitHub App permissions reviewed; repository and environment authorization enforced; real staging deployment and rollback tested; external deployment reconciliation verified; audit history complete; no secret leakage; runbook documents setup, onboarding, failures, uncertain dispatch recovery and manual emergency rollback. Production actions are enabled per service only after its workflow and artifact retention have been validated.

## 14. Decisions and open dependencies

- Confirm actual deployment providers and existing workflow conventions before implementing provider-specific rollback scripts.
- Inspect the local application to determine which features already exist; this PRD does not claim that any particular feature is already implemented.
- Confirm GitHub organization slug, App installation permissions, team-to-role mapping and production approvers.
- Confirm registry retention, release identity, deployment configuration versioning and database migration compatibility policy per service.
- Confirm hosting, database backup policy, expected scale and notification destinations. Performance and retention values above are proposed defaults, not measured Samora requirements.
- Use existing local application as the baseline under its new name. No repository lifecycle or upstream synchronization functionality is part of this product.
