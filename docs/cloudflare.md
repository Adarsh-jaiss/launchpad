# Cloudflare staging

You can run Launchpad locally while deploying a connected GitHub repository to Cloudflare. Hosting Launchpad itself on Cloudflare is a separate option. Both paths publish public HTTPS endpoints. Use a dedicated test account, a Workers plan with [Containers enabled](https://developers.cloudflare.com/containers/get-started/), a workers.dev subdomain and a scoped API token. Building images, running services and storing data can incur charges.

## Enable Cloudflare

Cloudflare starts off for each GitHub OAuth user, including existing users after migration 008. Monitoring, services and staging database rollback work without it.

1. Open **Integrations → Enable Cloudflare**. To try the preview, choose **Try sample connection**. The preview accepts no credentials.
2. In live mode, enter your account ID and an API token scoped to read the Workers subdomain. Choose **Verify and connect**. Launchpad sends the token to the Cloudflare account verification endpoint and retains only the verified account ID.
3. Open **Deployments** to select a repository. Each repository has one shared staging project. Users must verify the matching account and have the appropriate Launchpad and GitHub permissions. The deployment token for that project is separate from your verification token.

**Turn off Cloudflare** clears your account link and disables new deployment operations for you. Previously submitted GitHub workflows may finish. Their results can still be reconciled. Existing resources, shared project settings and GitHub secrets remain in place. To change accounts, turn the integration off and verify the new account. To remove a repository connection, use its **Connection settings** before turning off the integration, then review and revoke its GitHub secret and provider token separately.

## Deploy a connected repository

1. [Sign in with GitHub OAuth](getting-started.md) as a Launchpad admin with admin and push access to your connected repository. Protect its default branch. Review the Dockerfiles, build contexts and any existing workflows triggered by a push. Use staging credentials and trusted runners.
2. In **Deployments**, select the repository and choose **Authorize workflow updates** if prompted. GitHub asks for the [`workflow` scope](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps). This permission extends beyond the selected repository. The review screen shows where Launchpad will write.
3. Check the account ID. Enter a project name and a separate deployment token over HTTPS or loopback. Restrict it to this account. It must read the Workers subdomain, deploy Workers and container images and manage the optional KV and R2 resources you choose. Verification checks the subdomain. Only the deployment exercises write access.
4. Configure a root service and up to five additional services. Each directory needs a committed Dockerfile. Each service must listen on its configured port and return a 2xx response to an unauthenticated GET at its health path. Use an external database for durable state. Enable KV or R2 if needed.
5. Choose **Add variable**, select a service and enter its environment variable name and value. Repeat for each runtime setting. Keep your own secure copy for recovery.
6. Review the **repository, default branch and commit**. Use **Download files to review** to inspect the exact files. Confirm the changes and choose **Commit and deploy**. Launchpad adds missing files in a single commit to the displayed branch, which may be named `main`, `release` or something else. It reuses identical files. It stops if a file differs, branch rules reject the push or the reviewed head has changed.
7. Launchpad checks or creates the `launchpad-cloudflare` GitHub environment with **Protected branches only**, replaces `LAUNCHPAD_CF_TOKEN`, saves the variables and queues a deployment of the verified revision. Follow **Release history** and complete any required approvals in GitHub. For later deployments, a production operator or admin with repository write access supplies a reason and chooses **Deploy**.

The commit contains only `.github/workflows/launchpad-cloudflare.yml`, `cloudflare/deploy.mjs`, `cloudflare/worker.mjs` and `cloudflare/proxy.mjs` when all four are missing. If a pull request is required, merge the downloaded files through your normal review process, preserve their exact contents and retry setup at the new head. Launchpad never force pushes or changes branch protections.

If you require reviewers for the first run, configure the [GitHub environment](https://docs.github.com/en/rest/deployments/environments) before choosing **Commit and deploy**. Launchpad keeps existing reviewers and rejects incompatible branch policies. All protected branches and other workflows targeting the environment may be able to use its secrets. Restrict who can modify those branches, workflows and environment settings.

**Interrupted setup** can leave the commit, environment or a subset of secrets in GitHub. Check the default branch, environment and **Release history** before retrying. If GitHub is still indexing the workflow, wait for it to appear under Actions and refresh. If the project is already connected, check for an existing request before starting another deployment. Disconnect an incomplete project before trying setup again.

| Directory | Route | Port | Health | Forwarding example |
|---|---|---|---|---|
| `web` | `/` | 3000 | `/healthz` | `/login` reaches the web container at `/login` |
| `api` | `/api` | 8080 | `/readyz` | `/api/orders?limit=2` reaches the API at `/orders?limit=2` |

The Worker matches the longest complete route segment and removes its prefix. Applications mounted below the root should generate links, cookies and redirects for their public prefix. The public address is `https://lp-<repository-id>-<project>.<subdomain>.workers.dev`. Each service has a Durable Object per release. Idle containers can stop after three minutes, so allow for cold starts and pauses in background polling.

### Runtime settings and storage

In **Deployments → Environment variables**, a Launchpad admin with repository admin and push permissions and a matching Cloudflare account can add variables, replace values and remove variables. Choose **Manage** beside an existing name. Changes take effect on the next deployment. Wait for pending runs to finish before rotating credentials. Restarting a container on an old release or restoring that release can bring back its previous configuration. Revoke compromised credentials with their issuer.

To rotate the project token, choose **Connection settings → Replace deployment token**. Launchpad checks the linked account and workers.dev subdomain before replacing the deployment secret. Verify the next run and revoke the superseded token in Cloudflare. Edits are blocked while Launchpad sees a pending or unresolved deployment or restore.

- Use up to 32 variables per project, each with 1–5,000 bytes. Names start with an uppercase letter and may contain uppercase letters, digits and underscores up to 64 characters. `PORT`, `LAUNCHPAD_*` and `CLOUDFLARE_*` are reserved. You can use the same name on different services. For example, give the web service `PUBLIC_API_PATH` and the API service `DATABASE_URL`.
- The server briefly processes values in memory. Disable request body logging and tracing on this route. Launchpad encrypts each value for [GitHub Actions environment secrets](https://docs.github.com/en/rest/actions/secrets). Only service assignments and names appear in the editor. Values cannot be recovered through Launchpad. Authorized GitHub administrators retain GitHub's native controls.
- The publishing step supplies each runtime variable as a [Worker secret](https://developers.cloudflare.com/workers/platform/limits/). Each container receives its assigned variables plus `PORT` and `LAUNCHPAD_RELEASE`. Keep secrets out of variable names, Dockerfiles, build arguments, public assets and deployment reasons.

### Storage options

- **Workers KV** caches eligible anonymous GETs under `/static/` and R2-backed `/assets/` per release. Responses must be public, have a supported media type, an explicit max-age of at least 60 seconds and a known size up to 1 MiB. TTL is capped at 300 seconds. Cookies, authorization, query strings, ranges, conditional validators, Vary and Set-Cookie bypass lookup or storage. Keep personalized data out of these paths.
- **R2** reserves `/assets/` and uploads supported files from `launchpad-public/` under the release ID. Treat every file there as public and trusted. Keep earlier release objects while those versions remain restore targets. The Worker exposes reads only.

## Upgrade an older connection

The old `LAUNCHPAD_RUNTIME` JSON secret is no longer read by the connected repository workflow. Finish or reconcile pending runs, record the last verified release and retrieve the original values from your own vault. Choose **Connection settings → Download current workflow kit**. Review and merge all four files on the protected default branch. Disconnect the old project and run setup again with the same project name, service routes and the individual values. Each connection has its own approval and release history. Previous restore targets stay with the old connection. Verify the new release before retiring any old secrets. Disconnecting alone leaves GitHub secrets and provider resources in place.

## Check a deployed version

**Last verified release** shows the recorded release ID, original source SHA, Worker version and observation time. Use **Check now** to compare a fresh probe with these recorded values. Every service check must pass and both the release ID and Worker version must match. The check never rewrites history. After a failure, inspect the Worker before continuing. A later deployment or configuration change can invalidate an earlier check.

Recent requests show the requesting user and workflow revision. **Verification details** shows the original source SHA after a restore, even if the workflow itself ran at a newer commit. The current connection displays the latest 30 deployment or restore requests.

## Rehearse a restore

Deploy two distinguishable revisions. Record each GitHub run and inspect `GET /.well-known/launchpad` for the release ID, [Worker version](https://developers.cloudflare.com/workers/runtime-apis/bindings/version-metadata/) and one true result per service. Check app behavior, assets and database compatibility. In **Release history**, expand **Roll back to this release** on the earlier successful deployment, supply a reason and type the displayed `RESTORE` confirmation. Approve the run and verify the original version, release ID and service behavior again.

The workflow uses [Worker rollback](https://developers.cloudflare.com/workers/versions-and-deployments/rollbacks/). It requires a retained version under the same connection and matching current release. Review [container rollout behavior](https://developers.cloudflare.com/containers/platform-details/rollouts/) and retained images before relying on a restore. It does not rewind PostgreSQL, KV or R2. Coordinate [migration rollback](actions.md) separately. A passing probe samples the Worker and services at one point in time. It cannot prove an image digest across all locations.

If GitHub or the health probe gives an uncertain result, stop new changes. Check the GitHub attempt, Cloudflare deployment history, public probe and application logs together. A failed run can leave resources deployed. An unknown request holds the staging lock. Preserve evidence and follow the [recovery procedure](deployment.md) before retrying. Disconnecting revokes the Launchpad policy. Remove GitHub secrets, revoke the token and clean up Workers, containers, stored images, KV and R2 separately when retiring a project.

## Host Launchpad at launchpad.sixteenlabs.space

The self-hosting entry point uses the dedicated Worker `launchpad-sixteenlabs` with a [Cloudflare Custom Domain](https://developers.cloudflare.com/workers/configuration/routing/custom-domains/). It sets `workers_dev` and preview URLs to false, sets `BASE_URL=https://launchpad.sixteenlabs.space` and checks the same hostname after deployment. Cloudflare manages the DNS record and certificate. Do not create a CNAME. A deployment can incur charges for Containers, KV and R2.

### Check container placement

Only the Sixteen Labs host requests [Worker placement](https://developers.cloudflare.com/workers/configuration/placement/) near Singapore and the [Southeast Asia location hint](https://developers.cloudflare.com/changelog/post/2026-06-19-apac-ne-apac-se-location-hints/) for new release objects. These settings cannot guarantee a [container location](https://developers.cloudflare.com/containers/concepts/placement/). A cold start can change it. The host check reads the [runtime country](https://developers.cloudflare.com/containers/configuration/environment-variables/) through `X-Launchpad-Country` on `/readyz`. It reports the database readiness time and fails verification for any country outside Singapore or India, including an absent header on older releases. A failed check leaves the running version in place. Run `make cloudflare-status` again to sample current placement. An edge IP alone cannot establish where the container runs.

### Set up the account

1. Verify that `sixteenlabs.space` is an active zone in the target account. Enable Containers and R2. Use an account-scoped token with access to deploy Workers and container images, manage custom domains, KV and R2, and read the zone and DNS records. The preflight checks [Worker domains](https://developers.cloudflare.com/api/workers/domains/methods/list/) and [DNS records](https://developers.cloudflare.com/api/dns/records/methods/list/). It stops for conflicting mappings or insufficient read access. The write permissions are exercised during deployment.
2. [Register a GitHub OAuth App](https://github.com/settings/applications/new) with homepage `https://launchpad.sixteenlabs.space` and callback `https://launchpad.sixteenlabs.space/auth/github/callback`. Check the signed-in owner with `gh api user --jq .id`. This numeric user ID receives the first admin role.
3. Provision a dedicated, externally reachable PostgreSQL database. The connection string must use `sslmode=verify-full` and a server certificate trusted by the application container. Startup applies the embedded migrations. Back up an existing Launchpad database first. Keep the same session and encryption keys across releases. Losing the encryption key makes stored OAuth tokens unreadable.

### Publish from a workstation

Use Node 22.9 or later, Docker with Linux amd64 support, Wrangler 4.173.1, Go 1.25+, npm, psql, OpenSSL and curl. If Wrangler is outside PATH, set `WRANGLER` to its absolute executable path. Keep the filled `.env.cloudflare` private. Create it only if it does not already exist.

```sh
test -f .env.cloudflare || (umask 077 && cp .env.cloudflare.example .env.cloudflare)
```

Use `LAUNCHPAD_NAME=launchpad-sixteenlabs` and `LAUNCHPAD_DOMAIN=launchpad.sixteenlabs.space`. Leave `WORKERS_SUBDOMAIN` empty. Fill the two Cloudflare values, three GitHub values, database URL and persistent keys. For a new installation only, generate missing keys with `make keygen`. Use a password manager to keep a backup.

```sh
make cloudflare-verified
```

The command checks configuration and domain ownership, then runs `make verify-host` with temporary PostgreSQL and Docker containers, fixture credentials and local ports. It runs Go race tests, migration tests, the UI preview, the live Linux image and OAuth redirect checks. It validates the Worker with a dry run before publishing the root Dockerfile, Worker, KV and R2. The deployment waits for the expected release ID, Worker metadata and container readiness over HTTPS. The final smoke probe checks the public assets, sign-in boundary, secure OAuth state cookie and callback destination without completing GitHub consent.

- `make cloudflare-check` bundles the Worker with a fixture image and has no live provider checks.
- `make cloudflare-preflight` checks configuration, the domain and required local deployment tools without provisioning.
- `make cloudflare` runs the deployment and smoke probe directly.
- `make cloudflare-status` checks the running release and then runs the smoke probe against `launchpad.sixteenlabs.space`. It needs no Cloudflare token or local environment file.
- `make cloudflare-smoke` checks the public Launchpad hostname without publishing. For a different domain, run `node cloudflare/smoke.mjs https://your-host.example.org`.

For workers.dev hosting, omit `LAUNCHPAD_DOMAIN`, specify `WORKERS_SUBDOMAIN` and use `https://<name>.<subdomain>.workers.dev/auth/github/callback` in GitHub. A custom hostname should be one label directly under the zone.

### When upload succeeds and verification times out

Keep the Wrangler **Current Version ID** and the release ID printed by the deployment script. Check the existing deployment before attempting another upload. Both pins are optional. Without them, the command checks whichever version is currently serving.

```sh
make cloudflare-status EXPECTED_VERSION="$worker_uuid" EXPECTED_RELEASE="$release_uuid"
```

Set the shell variables to the actual IDs before running this example. If you only have the Worker version, omit the release argument.

| Probe result | What to check |
|---|---|
| DNS lookup failed | Compare local resolution with a public lookup. Check the custom domain binding in Workers and the active zone. |
| TLS verification failed | Check **SSL/TLS → Edge Certificates** for an active certificate covering this hostname. Keep TLS verification enabled. |
| HTTP redirect or missing metadata | Check that `/.well-known/launchpad` reaches the intended Worker without a redirect, login challenge or cached error page. |
| Failed readiness for Service0 | Open **Containers → launchpad-sixteenlabs-service0 → Logs**. Check startup, database connectivity, migrations and the application readiness path. |
| Release or Worker version mismatch | Compare the live IDs against the deployment log and the active version in Workers. Check for another deploy or rollback. |

If public DNS already lists an A record, you can test that address while local DNS catches up. Use an address returned by a current lookup for this hostname. The example uses a documentation address that must be replaced.

```sh
dig +short launchpad.sixteenlabs.space A @1.1.1.1
make cloudflare-status EDGE_IP=192.0.2.7
```

The edge test keeps the original HTTPS hostname and validates its certificate. It changes no system settings. Success confirms that one edge address serves the app. Rerun `make cloudflare-status` without `EDGE_IP` to verify ordinary hostname resolution. The smoke probe stops at the GitHub redirect. Complete a real sign-in separately.

### Publish from GitHub Actions

The optional **Deploy Launchpad to Cloudflare** workflow runs manually on `main`. Create a separate `launchpad-host` GitHub environment with deployment restrictions and trusted reviewers. Keep these secrets separate from the workflow kit used for connected repositories.

| Local name | Environment secret |
|---|---|
| `CLOUDFLARE_ACCOUNT_ID`, `CLOUDFLARE_API_TOKEN` | Same names |
| `GITHUB_OWNER_ID` | `LP_OWNER_ID` |
| `GITHUB_CLIENT_ID` | `LP_OAUTH_ID` |
| `GITHUB_CLIENT_SECRET` | `LP_OAUTH_SECRET` |
| `DATABASE_URL`, `SESSION_SECRET`, `ENCRYPTION_KEY` | Same names |

Both the PostgreSQL suite and container smoke tests run before the job using deployment secrets. Only the publish step receives those secrets. A normal push does not start this deployment.

### After publishing

Confirm the public readiness probe, sign in through GitHub and connect a disposable repository. Exercise deployment, cancellation and rollback in staging before onboarding a real service. Use a separate staging-only database for the migration rehearsal. A cold container can pause background polling. Verify resumption before leaving a deployment unattended. If a probe times out, inspect Worker versions, DNS, TLS, container logs and database connectivity before retrying. Deployment may already have created billable resources.
