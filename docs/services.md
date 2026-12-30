# Services and GitHub deployments

Sign in through GitHub OAuth and connect the repository under **Repositories**. Wait for the initial sync. A Launchpad admin with GitHub admin access to that repository can register services. Connected users with repository access can read the registry.

## Register a service

1. Open **Services → Register service**. Select the repository first.
2. Enter a display name, stable slug and owning team. Use `.` for the repository root or a directory such as `apps/portal`. The path is descriptive. Launchpad does not inspect changed files to infer which service a commit affects.
3. Optionally choose an active workflow from the latest GitHub sync. The service filter in **Pipelines** shows all attempts with that repository and workflow ID. Multiple services can share a workflow. Changing the mapping changes the filtered view of past runs.
4. Optionally enter up to ten comma-separated GitHub environment names. For independent histories, each service needs its own environment names in the repository. Names are reserved case-insensitively. Check spelling before saving. You can append names later. Launchpad never creates GitHub environments from this form.
5. Optionally paste a trusted HTTPS monitoring dashboard URL without credentials, query parameters or fragments. The link opens in the browser. Launchpad never fetches it.
6. Save the service. Expand a deployment to inspect its full SHA, GitHub deployment ID, actor and timestamps. Use **Service settings** to edit the record. Refresh before retrying a stale edit.

| Service | Directory | Workflow | GitHub environments |
|---|---|---|---|
| Customer portal | `web` | Web CI | `web-staging`, `web-production` |
| Dashboard API | `api` | API CI | `api-staging`, `api-production` |

## Reading the results

**Overview** shows the five most recent reports across active services, taking the latest deployment per environment. The period selector applies to pipeline statistics. **Services** shows the most recent workflow outcome separately. Each service page displays up to 30 collected deployments per environment. A GitHub success does not establish which artifact is running. Only the [Cloudflare deployment flow](cloudflare.md) can create a Cloudflare restore candidate.

The OAuth poller uses an active connected session. After a successful repository sync it checks at most one due environment, requesting the five most recent deployments and one status for each. Each environment waits at least five minutes between checks. Rate limits can extend that interval. History accumulates over time. Older deployments, bursts of more than five and later changes to older statuses can be missed. An empty or unrecognized status is unknown. A failed fetch leaves previous reports intact. Data older than 15 minutes or affected by a sync error is marked stale.

**Archive service** pauses new deployment imports and preserves existing history. Reactivating resumes imports. Slugs and environment assignments stay reserved so archived history cannot move to another service. The linked workflow remains a repository-wide feed. Archiving does not cancel workflow runs, decommission a container or revoke a deployment policy. Manage those separately under **Repository actions** and **Deployments**.
