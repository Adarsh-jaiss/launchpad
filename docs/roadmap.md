# Requirements and delivery plan

The [product requirements](https://github.com/adarsh-jaiss/launchpad/blob/main/PRD.md) define release acceptance. This inventory covers all 20 requirements. The current priority is OAuth and GitHub Actions. Production readiness remains unverified.

| Phase | Current status |
|---|---|
| 1. Baseline | Implemented in the workspace |
| 2. Authentication, GitHub and database | OAuth App and App installation paths implemented. Live consent, grants and database testing remain open. |
| 3. Pipeline monitoring | Multi-repository selection, connected feeds, jobs, logs and attempt history implemented. Live refresh and load verification remain open. |
| 4. Service and release registry | Service registration, GitHub environment histories, workflow filters, Cloudflare staging routes and observed release history implemented. Artifact provenance and the general registry remain open. |
| 5. Controlled execution | OAuth dispatch, rerun, retry failed jobs, cancel, audit and verification implemented. Cloudflare setup publishes to the reviewed default branch, manages environment secrets and queues staging. Real repository testing remains open. |
| 6. Rollback | Staging plan, confirmed apply and cross-repository rollback history implemented. Cloudflare staging restore checks the release, version and service health. Both paths need live rehearsal. |
| 7. Production readiness | Pending evidence, recovery testing and permissions review |
| 8. P1 enhancements | Planned |

The phase numbers retain the original PRD order. The updated scope moves GitHub workflow controls ahead of provider work. The first opt-in provider is [Cloudflare staging](cloudflare.md). AWS remains planned.

## Baseline assessment

The inherited Go application had one server, a separate mock router, Go templates with HTMX and Tailwind, an OAuth App, encrypted user tokens, database sessions and a small embedded migration runner. Its four tables were users, sessions, tracked_repos and cached_workflows. Repository bookmarks belonged to individual users. The application queried Actions directly and kept neither an organization-wide run history nor a durable delivery queue.

The original router gated GitHub operations on sign-in alone. User-selected repository paths reached environment, secret, variable, Terraform form, configuration export and arbitrary dispatch handlers. The current router omits that entire surface. The parser packages and old templates remain for reference. Neither mock data nor legacy workflow definitions establish trust.

## Requirement inventory

| PRD | Baseline and work delivered | Remaining acceptance work | Phase |
|---|---|---|---|
| FR-01 App | Reused go-github. Added OAuth repository connections, installation checks, expiring installation tokens, paginated repositories, workflows, recent runs and sync status. | Install on a test org, verify granted permissions, sync members and teams, show permission gaps, handle installation changes immediately and add manual resync. | 2 |
| FR-02 Identity | Extended signed sessions and encrypted tokens with PKCE, App membership, OAuth workspace bootstrap, explicit roles, per-request scope, origin checks, database logout and admin revocation. | Team and environment bindings, test expiry and removal against a real installation, review token retention and session policy. | 2 |
| FR-03 Overview | Overview aggregates authorized attempts by UTC day, success rate and active status. Overview also shows recent GitHub deployment reports by environment. | Build combined filters, health counts, running and failed totals, recent deploys, rollbacks and pending approvals from authorized records. Provide links and separate runtime health from CI. | 3–4 |
| FR-04 Services | [Services](services.md) supports ownership, directories, multiple environments, workflow links, dashboards and audited archival. | Validate service-specific execution policies and rehearse a live monorepo with two independent environments. | 4 |
| FR-05 Repositories | Reused cards, search, bookmarks and details. Added scoped pagination, search, visibility, sorting, metadata, API details and ID-based bookmarks that survive rename. | Add contributor and team access, workflow definitions, recent status, services and deployment history to repository views. | 3–4 |
| FR-06 Pipelines | Added scoped attempt history, cursor API, search, dates, actor, branch, workflow and status filters, job pagination, attempt links, service filters and approved Actions controls. | Recover older attempts missed before first sync, durations, commit metadata, dependency data where exposed, approval state and real-repository control verification. | 3, 5 |
| FR-07 Logs | Reused escaped job logs. Added credential-free downloads, size limits, control removal, search, copy and download. | Verify real storage hosts, distinguish expiry from processing where supported, improve active-run refresh and test large logs in a browser. | 3 |
| FR-08 Deployments | Bounded GitHub deployment polling feeds service histories. Cloudflare requests link to runs and successful Worker observations. | Separate durable requests, external deployments and observed state. Reconcile deployment events, missing reports and partial rollouts. | 4–5 |
| FR-09 Environments | Local environment mappings keep GitHub deployment reports separate by service. | Add local targets, approval policy, environment-specific grants, version differences and isolation tests. | 4–5 |
| FR-10 Releases | Cloudflare release history stores request, policy, release and Worker version IDs with observation time. | Persist artifact, source, spec revision, provenance, verification history and availability. Test two artifacts from one SHA. | 4 |
| FR-11 Rollback | Implemented a guarded Cloudflare staging restore and [staging migration operations](actions.md) separately from the [application release contract](workflow-contract.md). | Extend validation, locking and confirmation to the production contract. Prove immutable artifact identity independently. Exercise all failure modes in staging. | 5–6 |
| FR-12 People | Membership checks now establish active access. | Read-only members and teams, attributable activity, access where available and explicit missing fields. Reconcile removals. | 2–3 |
| FR-13 Audit | Began a database audit trail for sign-in outcomes, session lifecycle, admin revocations direct role changes, connections, approvals and workflow requests. | Correlate requested and final outcomes including denied writes, extend audit coverage, apply restricted runtime grants, implement scoped filtering and exports. | 2–5 |
| FR-14 Events | Added raw-body verification, deduplication, durable local processing, retries, attempt ordering and scheduled backfill. | Add job, deployment, repository, membership, team and installation events, faster active-run checks, failed event inspection and audited replay. Test outage recovery. | 2–4 |
| FR-15 Settings | Added validated configuration, readiness and sync freshness. Removed privileged legacy routes. | Admin diagnostics, rate-limited resync, bindings, service policies, retention and notifications with audited updates. | 2–5, 8 |
| FR-16 Health | The Cloudflare probe checks the Worker version, release ID and every configured service after a run. | P0 requires version and health evidence for activation. Add optional allowlisted provider polling and dashboard links in P1. | 4–6, 8 |
| FR-17 Notifications | No delivery module. | Persist deduplicated deliveries with retry, severity and destination rules. Keep outcomes independent of notifications. | 8 |
| FR-18 Compare | GitHub links already exist. | Compare commits, artifacts and config while showing divergent history, inaccessible and truncated data. | 8 |
| FR-19 Analytics | Overview aggregates recorded attempts for the requested interval. Repository observability samples up to 100 runs. | Compute documented denominators and percentiles from complete scoped records. Separate skipped and cancelled runs. | 8 |
| FR-20 Approvals | The new feed displays waiting status. | Show actual protected-environment review state in P0. Add optional freezes and extra approvals via shared workflows in P1. | 3–5, 8 |

## Build sequence and exit checks

1. **Contain the baseline.** Keep the existing Go application, give it a dedicated database, map all entry points and replace the router with an explicit allowlist. Tests cover disabled routes and preview rendering. Validate the database upgrade before a live rollout.
2. **Finish the foundation.** Run PostgreSQL CI, configure one nonproduction App installation, compare its repository list with two users' distinct scopes, then finish identity sync and audit. Exercise removed members, missing permissions, installation suspension, 403/429 responses, duplicate events, restarts and dead-letter recovery.
3. **Finish read-only monitoring.** Reuse the attempt projection for the overview and repository details. Add directory views, approval information and job reconciliation. Verify UTC/local time, keyboard navigation, text status, empty/error states, deep links and SSE reconnect in a real browser. Measure webhook-to-visible latency.
4. **Establish deployment truth.** Add service, environment, release, deployment, observation and state migrations in dependency order. Authenticate reports, verify external deployment identity and preserve Unknown when evidence is missing. Test archive, rename, isolation and partial rollout.
5. **Verify controlled execution.** Exercise the durable queue against a connected test repository. Extend policy checks to future deployment and release operations. Test stale expected versions, duplicate keys, unclassified workflows and recovery after ambiguous network responses.
6. **Prove one staging restore.** Inspect the actual provider, registry and schema policy. Add an approved workflow for one service. Capture current and restored digests, spec revision, observed version, health evidence and approval history. Test missing artifacts, conflicting external deploys, failed verification and duplicate clicks. Stop onboarding if any check fails.
7. **Validate operations.** Review App permissions and database grants, test backups and upgrades, load test, instrument alerts and verify GitHub deploys continue during a platform outage. Enable production only per service after a signed-off evidence review.
8. **Deliver P1 independently.** Introduce optional health integrations, notifications, comparisons, analytics, freezes and extra approvals after P0. Require each feature to respect existing authorization and failure isolation.

## Release evidence still required

| Area | Proposed target and evidence |
|---|---|
| Speed | List and overview p95 below 500 ms for 20 concurrent engineers and 100 repositories. Measure full request latency including identity calls. Exclude external log retrieval. |
| Freshness | At least 95% of received workflow events visible within 10 seconds. Compare receipt, projection and browser refresh timestamps. |
| Availability | Target 99.5% monthly. Exercise database restart, backlog drain, reconnect and independent GitHub execution. |
| Recovery | Demonstrate daily encrypted backups with 24-hour RPO and 4-hour RTO in a separate restore environment. |
| Retention | Confirm proposed 30-day webhook, 180-day run and 365-day audit windows. No automatic purge is enabled. Preserve operational release metadata. |
| Security | Negative tests for every role and scope, private logs, cross-origin writes, token leakage, replay, ambiguous dispatch and protected approvals. |
| Onboarding | Confirm organization and team policy, deployment provider, immutable artifact retention, spec source, migration compatibility owner, hosting and notification destinations. |

The next milestone is an OAuth rehearsal with a disposable repository and staging database. Verify denied writes, successful dispatch, reruns, cancellation, stale plan rejection and one reversible migration before onboarding a service.
