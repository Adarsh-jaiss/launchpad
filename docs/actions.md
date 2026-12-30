# Manage GitHub Actions

Use [OAuth setup](getting-started.md) to connect a repository. GitHub runs each workflow with its own permissions, branch rules, runners and environment approvals. The staging migration workflow keeps its database URL in GitHub. [Cloudflare staging](cloudflare.md) has a dedicated token setup page and restricted deploy and restore operations.

## Connect and monitor

1. Choose **Sign in with GitHub**. Verify the requested [OAuth scopes](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps). The `repo` grant is broad and covers private repositories. A Launchpad selection limits what this application uses. The GitHub token itself can reach more repositories.
2. Find the personal or organization repository under **Repositories**, choose **Connect**, then open the repository. GitHub organization restrictions can prevent repositories from appearing. A local grant never adds GitHub permissions.
3. **Pipelines** combines connected repositories. Filter by owner/repository, branch, workflow, status, date or actor. Expand an attempt for jobs, steps and logs. **Manage workflow** opens controls. The repository page also has **Manage Actions** for workflows with no runs.
4. **Disconnect** removes your connection. It stops new requests and polling for that connection. It does not cancel a workflow already submitted, remove other users' connections, erase historical records or revoke the OAuth grant. Revoke the app in GitHub settings to withdraw the grant. Revoke workflow approval separately to disable it for everyone.

## Approve a workflow

Pick an active workflow. A Launchpad admin who also administers this GitHub repository reviews the linked file at the displayed commit. Inspect called actions, scripts, input use, environments and token permissions. Approvals apply to this repository across the workspace. Approve only workflows whose effects you understand. Keep production deploys, production migrations, secret editors and arbitrary command runners outside the allowlist.

| Kind | Who may execute with GitHub write access | Allowed operations |
|---|---|---|
| Non-production CI (`ci`) | Developer, production operator, admin | Manual dispatch, rerun, rerun failed jobs, cancel |
| Restricted CI (`restricted`) | Production operator, admin | Same controls for sensitive CI |
| Staging database rollback (`migration`) | Production operator, admin | Plan and separately confirmed apply only |
| Cloudflare staging (`cloudflare`) | Production operator, admin | Deploy or restore through **Deployments** |

Viewers can see authorized repositories, runs, logs and request history. Archived repositories are read-only. CI dispatch supports no inputs or named booleans and safe choices from `workflow_dispatch`. Unconstrained strings, environment selectors, unknown fields and altered choice values are rejected. Never put credentials in reasons, workflow inputs or run names. Reasons are visible to authorized repository readers.

Approval records bind the numeric repository and workflow IDs, full name, default branch, path and workflow file blob. Review a changed definition again after revoking its old policy. Each submission also pins the displayed branch head. The worker compares that head again before sending. GitHub resolves a branch at dispatch time, so a ref can still move. Protect the default branch and called code. Approval of one file cannot guarantee the behavior of mutable scripts or third-party actions. The rollback example checks the expected SHA inside the run.

## Run and recover

- Select the inputs, give a reason and click **Run workflow**. Only the default branch is available. Push-only workflows have no manual dispatch button.
- Use **Rerun all jobs** on a completed default-branch push at the current head or a manual run originally dispatched under this approval. **Rerun failed jobs** additionally requires a failed conclusion. Pull request and fork reruns are excluded. GitHub exposes attempts under one run ID.
- **Cancel run** targets an active push or manual attempt from the same repository at the current default-branch head. GitHub must return a cancelled conclusion for that attempt before the cancellation request succeeds.
- **Request history** checks active requests in the background. Refresh manually if a form is open. A queued request can still be denied if permissions, session, connection, workflow or revision change. A GitHub success reports only the outcome of the Actions run. It does not attest to runtime service health.
- If a request becomes **unknown**, inspect GitHub and the [recovery procedure](deployment.md). An unresolved send blocks conflicting actions. Never submit again to guess whether the original request ran.

## Staging database rollback

The reference [staging-rollback.yml](https://github.com/adarsh-jaiss/launchpad/blob/main/examples/staging-rollback.yml) is stored under `examples/` and is inactive in Launchpad. Adapt it in the target repository. This is a manual operator procedure, independent of a failed build or application restore.

### Onboard a disposable staging target first

1. Confirm a restorable backup and a reversible migration. The example assumes PostgreSQL, `public.schema_migrations(version bigint primary key)` with one positive version per applied migration, and a reviewed `db/migrations/<current>.down.sql` file. Version 0 means an empty ledger. The target must be the immediate predecessor. Tools with a single mutable version row, dirty bits, checksums, multiple ledgers, irreversible steps or nontransactional SQL need a purpose-built adapter.
2. Limit the GitHub environment `staging-database` to the protected default branch. Configure required reviewers, prevent self-approval where available and store a restricted staging-only `STAGING_DATABASE_URL` there. Use a runner with access to that staging database, `gh`, `jq` and `psql`. Keep production credentials and Launchpad's own database out of this workflow.
3. Review the down file as privileged code. It must contain transactional SQL only, without psql commands, transaction boundaries, ledger changes or external effects. Add application-specific postconditions inside the transaction. Share the `staging-schema` concurrency group and ledger locking convention with forward migrations and external writers. GitHub concurrency alone does not establish execution order.
4. Copy the adapted YAML into `.github/workflows/` via normal code review. Keep `workflow_dispatch` as the only event. Each job must declare the literal `environment: staging-database`. Approve it through **Manage Actions**. The example rejects GitHub reruns. People with direct GitHub access can still dispatch outside Launchpad, so enforce reviewer rules in GitHub as well.
5. Test against a disposable database. Include missing files, a stale ledger, broken down SQL, drift after planning, missing approvals, repeated attempts and backup recovery. Verify the resulting schema and application behavior independently.

### Plan and apply

Enter current and target numeric versions and a reason. **Plan rollback** checks the ledger read-only and reports the reviewed file checksum. It does not execute the down SQL or prove that data can be recovered. Check the plan run and backup. Refresh the workflow after GitHub reports success. Type the displayed confirmation, for example `ROLLBACK org/web staging 42 -> 41`, supply a reason and choose **Apply staging rollback**. Complete any required GitHub reviews.

The platform requires an unused successful plan from the same actor, connection, repository, policy, workflow, revision and versions within 30 minutes of submission. The original GitHub run must still be attempt 1 and successful. Apply consumes the plan even if later denied or failed. The example rechecks the plan and SHA, locks the ledger, checks both versions, runs one reviewed down file, updates the ledger and checks the target before commit. If the result is uncertain, stop and inspect the actual database.

| Required input | Value supplied by Launchpad |
|---|---|
| `operation` | Choice with ordered options `plan`, `apply` |
| `expected_version`, `target_version` | String inputs containing canonical nonnegative integers, at most 18 digits |
| `expected_sha` | String with the reviewed default-branch commit |
| `request_id` | String with the durable request UUID |
| `plan_run_id` | String with `0` during planning or the verified plan run ID during apply |

## HTTP contract

Use an authenticated browser session, the configured exact Origin and form encoding. The UI sets an `Idempotency-Key` for execution. Supply 16–100 characters from letters, digits, underscore and hyphen. Do not reuse a key for a different command. The server returns 202 with `request_id`, `state` and `status_url` for a durable request. Fetch the URL for current status. Errors include 403 for denial, 409 for stale or conflicting requests, 422 for invalid input and 503 for unavailable dependencies.

| Method and path | Fields or response |
|---|---|
| GET `/repos/{owner}/{name}/actions` | Workflow catalog. Select `?workflow={id}` to inspect the workflow, last 20 requests and recent runs. |
| POST `/api/v1/repos/{owner}/{name}/actions/{workflow}/policy` | Approve with `kind`, `head`, `blob` or revoke with `kind=revoke` and `policy` UUID. Returns 204. |
| POST `/api/v1/repos/{owner}/{name}/actions/{workflow}` | `policy`, `head`, `reason`, `action`. Use `dispatch` with `input.<name>`, or `rerun`, `failed`, `cancel` with `run` and `attempt`. Use `plan` or `apply` with `expected` and `target`. Apply additionally requires `plan` UUID and `confirm`. |
| GET `/api/v1/repos/{owner}/{name}/requests/{request}` | Repository-scoped request ID, action, state, detail, run ID and attempt. |

GitHub API references include [workflow dispatch](https://docs.github.com/en/rest/actions/workflows#create-a-workflow-dispatch-event) and [run attempts, reruns and cancellation](https://docs.github.com/en/rest/actions/workflow-runs).
