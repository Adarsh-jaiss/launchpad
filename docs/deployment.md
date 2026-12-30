# Operations runbook

This is a development and staging procedure. Production release gates remain open. Run one application instance during this phase. The [setup guide](getting-started.md) covers the test installation, first role and local database.

## Start and check

1. Provision a dedicated database and credentials. Never point the application or its tests at a business database. For the local demo, Compose creates a fresh `launchpad_data` volume. The old Dispatch volume is untouched. Existing name-only bookmarks on upgraded databases are retained but hidden. Users can track the intended repositories again by verified numeric ID.
2. Use a TLS proxy and the exact public BASE_URL. Preserve Origin, allow the OAuth callback and signed webhook path, turn off SSE buffering and allow 100-second event connections. Exclude authorization headers, cookies, query strings and signed URLs from access logs.
3. Supply external secrets, set PRODUCTION=true for hosted use and start the binary or container. Keep public network access limited to intended ingress. Verify the selected OAuth or installation permissions against setup.
4. Check `GET /healthz` for process liveness and `GET /readyz` for database access and schema compatibility. Check `/pipelines` for last successful synchronization. A ready process may have a stale or unavailable GitHub integration.

## Upgrade and recover

Back up before each schema change. Startup obtains a transaction-scoped advisory lock, applies missing embedded SQL files in order, records versions and verifies the contiguous sequence. Keep 001 unchanged. Add subsequent versions with fixed-width numeric prefixes. A failed transaction leaves the previous schema intact. A newer incompatible schema blocks readiness. Prefer a corrective forward migration. Restore a tested snapshot into an isolated database when a forward fix is unsafe. Never edit the version table to force a downgrade.

The local app performs its own migrations. Before production, separate DDL ownership from the runtime role, provide a dedicated migration step and grant runtime only the required reads and writes. Revoke audit UPDATE, DELETE and TRUNCATE privileges including inherited grants. Verify the runtime role cannot alter history. The public privilege restriction alone cannot restrict a table owner.

## Diagnostics

Run these queries as an authorized operator in the dedicated database. Avoid retrieving raw payloads or credentials.

```sql
SELECT login, last_sync_at, sync_error FROM organizations;
SELECT github_repo_id, synced_at, next_sync_at, sync_failure FROM tracked_repos;
SELECT id, repo_id, workflow_id, state, github_run_id, attempt, updated_at
FROM action_requests WHERE state IN ('sending','unknown','accepted','running');
SELECT state, count(*), min(received_at) AS oldest
FROM webhook_events GROUP BY state;
SELECT delivery_id, event_type, attempts, last_error, received_at
FROM webhook_events WHERE state = 'failed' ORDER BY received_at DESC LIMIT 20;
SELECT version, applied_at FROM schema_migrations ORDER BY version;
```

| Symptom | Action |
|---|---|
| Login denied | Check numeric binding, OAuth consent or App membership and repository visibility. Sign in again after token expiry. |
| Sync stale | For OAuth verify an active session and the connection status. For installations verify App ID pairing, private key, granted permissions, suspension and rate limits. Allow the serial worker to wait out the retry interval. Do not restart repeatedly to force sync. |
| Signature rejected | Verify the configured secret and that the proxy passes the original bytes and signature. For HTTP 413 inspect delivery size. |
| Delivery storage returns 503 | Restore database connectivity and request a GitHub redelivery with the original delivery ID. Check the queue and compare the next reconciliation to GitHub. |
| Failed event | Inspect delivery metadata, fix the projection or configuration and reconcile from GitHub. A duplicate delivery cannot reset a failed row. An audited replay control is still required. |
| Log unavailable | Verify the user has repository Actions access. Check completion, expiry, supported storage destination and size. Use the original GitHub link. |
| SSE disconnected | Check proxy buffering, idle timeouts and the authenticated session. Reopen the page for a new scoped snapshot. |
| Server outage | GitHub workflows continue independently. Restore the monitor and check the last sync, worker backlog and GitHub run samples. |

## Backup drill and release checks

Schedule encrypted daily backups after confirming company policy. Use a restricted backup account and a protected encrypted destination. Keep external key recovery separate from the database backup. Restore into a new isolated database with outgoing GitHub access disabled. Check version compatibility, identity binding, row counts, audit continuity and representative attempts before directing traffic to it. Invalidate restored sessions before serving traffic. Record the restore duration and maximum lost interval against the proposed 4-hour RTO and 24-hour RPO.

Before any execution rollout, add latency/error, delivery lag, job depth/age, rate limit, dispatch, verification and SSE metrics. Run the [phase gates](roadmap.md) and retain test evidence. Purge schedules, measured availability, backup automation and restore verification are outstanding.

## Future uncertain dispatch or rollback

For OAuth requests check the request UUID, actor, timestamps, expected SHA and exact run and attempt against GitHub. An expired sending lease, lost dispatch response, unverified revision or missing run ID can leave a request locked in `unknown`. Read errors continue polling until the request is 24 hours old. Check whether the actor has an active session and an unchanged connection. There is no automatic resend or UI unlock. Keep the lock until an authorized maintainer can document evidence of the outcome. For a migration verify the actual ledger and schema with its owner. Record the incident and evidence before a maintenance transaction resolves the original row to a proven terminal state. Never change an uncertain request back to queued. Re-plan after a failed apply.

For future application deployments, freeze further operations for the affected service and environment on an uncertain result. Match the request ID with the protected workflow, run attempt and deployment reports. Check actual artifact and health through the trusted verifier. Resolve the operation only with evidence. Never retry on timeout alone.

For emergencies use the service owner's independently approved GitHub workflow and existing environment reviewer rules. Confirm artifact availability and migration compatibility first. Restore the exact artifact and spec, then record observed version and health. If the service has no verified procedure, escalate to the owning team. Never guess provider commands or reverse database migrations automatically.
