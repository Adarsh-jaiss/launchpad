# Application architecture

One Go process hosts the HTTP server and two workers. A dedicated PostgreSQL database binds to one workspace. The configured integration determines the workers and credentials. GitHub Actions runs all jobs. The migration database URL stays in GitHub. During Cloudflare setup Launchpad receives a token, checks the account and encrypts it for the GitHub environment.

## OAuth workspace

Launchpad verifies the signed session cookie and reads the unexpired session, profile, current role and ordered connection IDs in one SQL statement. The page and sidebar share the resulting scope only for this request. No permission grant is cached between requests.

For OAuth workspace reads with one to three connections, Launchpad asks GitHub for those repository IDs concurrently. A missing repository drops out of view. Read-only access alone can include public repositories outside the user's affiliations, so Launchpad checks the full authenticated repository list if a result lacks write access. An empty workspace checks the signed-in GitHub identity. Discovery, writes and larger workspaces use the full list. After the first page, the reader fetches up to three advertised pages together, preserves order and rejects failed reads. GitHub App mode still requires organization membership and the installation scope.

The overview sends daily counts, six recent attempts and service summaries in one PostgreSQL batch. The full pipelines page batches the repository revision, sync state, attempts and service filters. API and partial reads omit the service list and revision. A service-specific filter first validates that service against the current repository scope. See [the timing checks](cloudflare.md#measure-page-speed).

```text
Browser → signed session → role and GitHub visibility → repository picker
                                      │
                           connected repository IDs
                              │                  │
                   poller → attempts → feed     review YAML at head
                                                 │
                                policy → durable request and audit
                                                 │
                                   worker checks user and policy again
                                                 │
                                   GitHub Actions → attempt verification
```

Migration 004 adds repository owner names, connection leases and sync status. The singleton uses the negative numeric owner ID and installation ID zero to keep OAuth workspaces distinct from positive installation identities. One SQL statement creates the workspace and grants its first admin. Revocation survives restarts. Repository selection is per user. Policy and run history are shared within the current repository scope. The OAuth callback checks the GitHub identity and local role. The repository picker loads the paginated list after redirect. A protected request requires a role and fresh GitHub visibility. Feed, job, log, observability and control routes additionally require a connection. Listing available repositories and connecting or disconnecting are separate operations.

The polling worker leases one connected repository with a bound, signed-in actor at a time. It checks GitHub by repository ID before storing repository and owner details. It syncs the last hour roughly every minute and reconciles workflow definitions and the configured history window every 15 minutes. Errors delay a connection for at least five minutes. Staleness uses the oldest sync in the caller's authorized selection. A session is required for polling. Reconnects preserve GitHub IDs. App and OAuth paths use the same attempt projection and SSE feed.

Migration 005 stores versioned `workflow_policies` and `action_requests`. A request binds the actor, connection generation, repository, approval, workflow, reviewed head, operation, nonsecret command and reason. A plan is a single-use foreign key. Partial unique indexes serialize active workflow operations, per-run cancellations and repository-wide migration operations. An actor and repository can reuse a client key only with the same command. Triggers write policy changes, repository connections and request transitions to the audit log.

The request row doubles as the job. A worker takes a due row with `FOR UPDATE SKIP LOCKED`, commits the claim, then performs the GitHub calls. It rechecks a live session, connection generation, local role, GitHub write permission, policy, head and operation eligibility. Migration apply revalidates the exact plan run. The send lease lasts two minutes with a one-minute processing deadline. A stale send becomes `unknown`. Only read checks are repeated. Successful dispatch must yield a run ID. Reruns expect the next attempt. Cancellation observes the original attempt. Checks run about every 20 seconds. See [the operator guide](actions.md) and [failure handling](deployment.md).

## Service and environment history

Migration 007 adds `services`, `service_environments` and `github_deployments`. A service links an optional workflow to a repository and binds distinct GitHub environments. The existing OAuth poller claims one due environment per repository pass. The service list reads only connected repository IDs. Deployment status and workflow conclusion remain separate from runtime health. See [Services](services.md) and decisions 21–22.

## GitHub App monitoring mode

The alternative installation mode uses read-only reconciliation and a signed webhook worker. It does not register workflow control routes.

```text
Browser ── OAuth + signed session ──► Go HTTP router ──► GitHub App user API
                                         │               membership, repositories, jobs, logs
                   scoped HTML / JSON ◄──┤
                    SSE refresh hints ◄──┤
                                         ▼
GitHub ── signed workflow_run ──► PostgreSQL webhook_events
                                         │ locked delivery
                                         ▼
                              repository + run attempts
                                         ▲
GitHub installation API ──► periodic reconciler ──► workflow definitions
```

## Component boundaries

| Location | Responsibility |
|---|---|
| `cmd/dispatch` | Load config, choose live or loopback mock router, migrate, bind installation, start workers and drain on shutdown. |
| `internal/config` | Environment parsing, origin, identifiers, RSA key file, webhook secret and backfill bounds. |
| `internal/auth`, `internal/models` | OAuth, PKCE, cookie verification, server sessions, encrypted user token, role and repository resolution, bookmarks. |
| `internal/github` | GitHub App JWT, in-memory installation token, user-scoped GitHub clients, job and log retrieval, legacy readers. |
| `internal/control` | Workflow schema inspection, approval, authorization, durable requests, GitHub mutations and attempt verification. |
| `internal/monitor` | Ingress, durable delivery processing, reconciliation, ordered run projection, filters and cursor pagination. |
| `internal/database` | pgx pool, embedded sequential SQL migrations, compatibility and startup advisory lock. |
| `internal/handlers`, `internal/tmpl`, `web` | Request adapters, HTML and partial rendering, embedded CSS and JS, JSON feed and SSE. |
| `internal/dispatch`, `internal/engine` | Legacy configuration parsers. No live route invokes the Terraform editor or dispatch logic. |

## Identity and access

1. The login handler stores a signed, encrypted state and PKCE verifier in a five-minute HttpOnly cookie. The callback checks state, exchanges the code and loads the GitHub user ID.
2. The ID must have a local binding. In installation mode the GitHub App user token must show active membership in the configured numeric organization and successfully enumerate the installation's authorized repositories. All pages must succeed. Users can have zero repositories.
3. The application encrypts the user token at rest. The signed session cookie contains a random identifier. The database enforces expiry. Each protected request repeats the role and GitHub checks with a ten-second scope deadline. An absent or revoked grant denies access. A failed dependency cannot broaden the scope.
4. Name-based routes match both components against the current scope. Cached reads use authorized numeric repository IDs. Migration 003 keys new bookmarks by GitHub repository ID. The UI intersects bookmarks with the current scope and uses current names. Legacy name-only bookmarks are retained but hidden until the user bookmarks the verified ID. Direct job and log requests use the user's token. A suspended installation cannot be replaced by an unrelated installation.
5. Browser writes require an exact Origin match. Sign-out removes the database session even when the GitHub token expired. Admin revocation deletes a user's sessions and records its outcome in one SQL statement.

All four roles can read their GitHub scope. Admins can also revoke sessions. OAuth execution additionally checks the [workflow role matrix](actions.md).

## Durable state and flow

Migration 001 contains `users`, `sessions`, `tracked_repos` and `cached_workflows`. The latter is an inherited, user-specific dispatch cache. Migration 002 adds the following records.

| Record | Identity and invariant |
|---|---|
| organizations | Singleton, numeric organization and unique installation. Startup refuses an identity mismatch. Stores the last successful full pass and sanitized error. |
| role_bindings | GitHub user ID, one explicit platform role. Can be provisioned before first sign-in. |
| audit_logs | Generated row ID and request UUID, source, actor when known, action, target, outcome and UTC timestamp. Database triggers capture role and session changes. |
| repositories | GitHub ID survives rename. Installation removal sets installed to false and retains history. |
| workflows | Repository and GitHub workflow ID. Missing definitions are marked removed after a complete listing. |
| workflow_runs | GitHub run ID and attempt. Timestamps, status, conclusion, SHA, branch, actors and repository FK. An attempt has no permission to change runtime state. |
| webhook_events | Delivery ID is the deduplication key. Raw bytes, attempts, due time and terminal state survive restart. |

In GitHub App mode the webhook handler limits the body to 5 MiB and verifies HMAC-SHA256 over the original bytes before decoding. A signed ping returns 204. Only workflow_run is currently projected. An accepted delivery returns 202 after insertion or a unique-key conflict. An unavailable store returns 503.

One worker takes a due row with `FOR UPDATE SKIP LOCKED`. A savepoint isolates the projection. An unsuccessful projection schedules another attempt after 1, 2, 4, 8 or 16 seconds. A sixth failure marks the delivery failed. Projection and completion commit together. Process loss releases the lock through rollback. No transaction spans a GitHub request.

The serial reconciler starts immediately, then waits 15 minutes between passes or longer after rate limits. It verifies the installation on credential refresh and reads repositories, workflow definitions and runs. Complete repository pagination precedes removals. Run windows split at high volume. A failure leaves previous results visible with a stale indicator. Both paths share an upsert that protects completed attempts. Earlier attempts unseen by the platform may require separate backfill.

## Live routes

| Surface | Methods and paths |
|---|---|
| Public | GET /, /login, /auth/github, /auth/github/callback, /static/*, /healthz, /readyz. App-only POST /api/v1/webhooks/github requires a signature. POST /auth/logout requires same origin and uses the signed session cookie. |
| Session | GET /api/v1/me, /api/v1/repositories, /api/v1/repositories/{id}, /pipelines, /api/v1/pipelines, /api/v1/events, /dashboard, /activity, /repos, /repos/search, /sidebar/repos. |
| Repository | GET /repos/{owner}/{name} with optional suffix /runs, /runs/{runID}/jobs, /jobs/{jobID}/log, /observability or /observability/history. POST and DELETE /track under the repository manage OAuth connections or installation bookmarks. |
| Admin | POST /api/v1/admin/users/{id}/revoke-sessions with a numeric GitHub ID and matching Origin. |
| OAuth actions | GET `/repos/{owner}/{name}/actions`, POST `/api/v1/repos/{owner}/{name}/actions/{workflow}` and its `/policy` subpath, GET `/api/v1/repos/{owner}/{name}/requests/{request}`. |
| OAuth services | GET `/services`, `/services/new`, `/services/{id}` and POST `/repos/{owner}/{name}/services` for admin registration, edits, archive and reactivation. |
| Cloudflare staging | OAuth GET `/deployments` and `/deployments/kit.zip`, POST `/repos/{owner}/{name}/cloudflare` and its `/check` subpath. Deploy, restore and revoke use the existing action and policy paths. |
| Disabled | Generic environment, variable and secret editing, export, advanced steps, refs, arbitrary dispatch and deployment report ingestion. |

`GET /api/v1/repositories` and `GET /repos` accept `q`, `visibility` (public, internal or private), `sort` (name or pushed) and `cursor`. Results include up to 30 authorized repositories. Use the last ID returned in `next_cursor` with unchanged filters. Restart the list if its cursor is no longer visible. Repository details use a numeric GitHub ID.

`GET /api/v1/pipelines` and `GET /pipelines` accept `repository_id`, `service_id`, `status`, `branch`, `actor`, `workflow`, `q`, `from`, `to` and `cursor`. Dates use inclusive UTC calendar days. Search covers run ID, SHA, repository, workflow and title. Pages contain up to 30 attempts ordered by creation time, run ID and attempt descending. Send the returned `next_cursor` with unchanged filters. A specific out-of-scope repository returns 403. Malformed or repeated filters return 400.

SSE checks the latest change time among authorized repositories every two seconds. The browser sends the revision from the first page in `since`. The server reads the revision before the runs, so a change during rendering triggers a refresh. A matching first connection sends a ready event and avoids a duplicate feed request. Browsers reconnecting with `Last-Event-ID` refresh the snapshot to include sync status. Each event carries an empty object. Each refresh checks authorization and defers swaps while a run is open. Streams end after 90 seconds. GitHub logs are fetched separately and never streamed through SSE.

## Deployment boundary

Migration 006 stores service configuration on each Cloudflare policy and records the observed release ID, Worker version and observation time in `cloudflare_releases`. Staging changes share a repository-wide exclusion index, including unresolved requests. The most recent successful observation supplies the expected current release.

GitHub Actions builds containers and runs Wrangler. The Worker forwards requests by path to a Durable Object per service and release. A public probe reports the release ID, Worker version and health checks. Both the runner and the control service query it. See [Cloudflare staging](cloudflare.md) for the trust boundary and [the workflow contract](workflow-contract.md) for the planned production evidence. The [roadmap](roadmap.md) lists the associated gates and the [decision record](decisions.md) explains the tradeoffs.

## Hosting the control plane

For the configured custom domain, HTTPS traffic to `launchpad.sixteenlabs.space` reaches the Launchpad Worker, then the release-specific Durable Object and Linux container. The app reads durable data from external PostgreSQL. The self-hosted instance uses OAuth and a single public origin. Connected repository deployments remain separate Workers with their own approvals and secrets. See [deployment and verification](cloudflare.md).
