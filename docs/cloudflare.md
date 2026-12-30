# Cloudflare staging

You can run Launchpad locally while deploying a connected GitHub repository to Cloudflare. Hosting Launchpad itself on Cloudflare is a separate option. Both paths publish public HTTPS endpoints. Use a dedicated test account, a Workers plan with [Containers enabled](https://developers.cloudflare.com/containers/get-started/), a workers.dev subdomain and a scoped API token. Building images, running services and storing data can incur charges.

## Deploy a connected repository

1. [Sign in with GitHub OAuth](getting-started.md) and connect a test repository. Use a Launchpad admin account with GitHub repository admin access.
2. Open **Deployments**, select the repository and download the workflow kit. Extract it at the repository root. Review and commit `.github/workflows/launchpad-cloudflare.yml` and `cloudflare/{deploy,worker,proxy}.mjs`. Preserve exact contents, including line endings. Review Dockerfiles, dependencies and build contexts for secrets.
3. Protect the default branch. Create the GitHub environment `launchpad-cloudflare` with **Protected branches only**. Require trusted reviewers and restrict who can modify workflows or approve a deployment. Other protected branches and workflows using the same environment may be able to access its secrets. Use separate staging credentials.
4. Enter the account ID, token and project name over HTTPS or loopback. Restrict the token to this account. It must read the Workers subdomain, deploy Workers and container images and manage enabled KV namespaces and R2 buckets. Connection tests the subdomain lookup. The first deployment exercises write permissions.
5. Configure the root route and up to five more services. Each directory is an independent build context containing a Dockerfile. Each service must listen on its configured port and return a 2xx response to an unauthenticated GET at its health path. Use an external database for durable state.
6. Review the token replacement notice and choose **Verify and connect**. Launchpad encrypts the token with the GitHub environment public key and replaces `LAUNCHPAD_CF_TOKEN`. The server processes the plaintext during setup. Exclude request bodies from proxy logs. Launchpad retains the project configuration in PostgreSQL.
7. A production operator or admin with repository write access can enter a reason and deploy the displayed default branch revision. Approve the GitHub environment request and follow the run from **Release history**.

| Directory | Route | Port | Health | Forwarding example |
|---|---|---|---|---|
| `web` | `/` | 3000 | `/healthz` | `/login` reaches the web container at `/login` |
| `api` | `/api` | 8080 | `/readyz` | `/api/orders?limit=2` reaches the API at `/orders?limit=2` |

The Worker matches the longest complete route segment and removes its prefix. Applications mounted below the root should generate links, cookies and redirects for their public prefix. The public address is `https://lp-<repository-id>-<project>.<subdomain>.workers.dev`. Each service has a Durable Object per release. Idle containers can stop after three minutes, so allow for cold starts and pauses in background polling.

### Runtime settings and storage

Add an optional `LAUNCHPAD_RUNTIME` secret directly to the GitHub environment. Its JSON keys are zero-based service positions in the form. Values are string maps. The deployment uploads a Worker secret and passes each container its own values plus `PORT` and `LAUNCHPAD_RELEASE`. Keep the service order stable and review secret assignments when reconnecting.

```json
{"0":{"PUBLIC_API_PATH":"/api"},"1":{"APP_ENV":"staging"}}
```

- **Workers KV** caches eligible anonymous GETs under `/static/` and R2-backed `/assets/` per release. Responses must be public, have a supported media type, an explicit max-age of at least 60 seconds and a known size up to 1 MiB. TTL is capped at 300 seconds. Cookies, authorization, query strings, ranges, conditional validators, Vary and Set-Cookie bypass lookup or storage. Keep personalized data out of these paths.
- **R2** reserves `/assets/` and uploads supported files from `launchpad-public/` under the release ID. Treat every file there as public and trusted. Keep earlier release objects while those versions remain restore targets. The Worker exposes reads only.

## Check a deployed version

For a previously connected repository, use **Connection settings → Download current workflow kit**. Review the changes and update `cloudflare/deploy.mjs` on the protected branch before the next operation. The script now requires the expected Worker version for restores. The original kit fails the exact-content check.

**Last verified release** shows the recorded release ID, original source SHA, Worker version and observation time. Use **Check now** to compare a fresh probe with these recorded values. Every service check must pass and both the release ID and Worker version must match. The check never rewrites history. After a failure, inspect the Worker before continuing. A later deployment or configuration change can invalidate an earlier check.

Recent requests show the requesting user and workflow revision. **Verification details** shows the original source SHA after a restore, even if the workflow itself ran at a newer commit. The current connection displays the latest 30 deployment or restore requests.

## Rehearse a restore

Deploy two distinguishable revisions. Record each GitHub run and inspect `GET /.well-known/launchpad` for the release ID, [Worker version](https://developers.cloudflare.com/workers/runtime-apis/bindings/version-metadata/) and one true result per service. Check app behavior, assets and database compatibility. In **Release history**, expand **Roll back to this release** on the earlier successful deployment, supply a reason and type the displayed `RESTORE` confirmation. Approve the run and verify the original version, release ID and service behavior again.

The workflow uses [Worker rollback](https://developers.cloudflare.com/workers/versions-and-deployments/rollbacks/). It requires a retained version under the same connection and matching current release. Review [container rollout behavior](https://developers.cloudflare.com/containers/platform-details/rollouts/) and retained images before relying on a restore. It does not rewind PostgreSQL, KV or R2. Coordinate [migration rollback](actions.md) separately. A passing probe samples the Worker and services at one point in time. It cannot prove an image digest across all locations.

If GitHub or the health probe gives an uncertain result, stop new changes. Check the GitHub attempt, Cloudflare deployment history, public probe and application logs together. A failed run can leave resources deployed. An unknown request holds the staging lock. Preserve evidence and follow the [recovery procedure](deployment.md) before retrying. Disconnecting revokes the Launchpad policy. Remove GitHub secrets, revoke the token and clean up Workers, containers, stored images, KV and R2 separately when retiring a project.

## Host Launchpad itself

Use Docker, Node 22 and Wrangler 4.173.1 on PATH. `make cloudflare-check` validates the Worker bundle with a fixture image. It skips Docker builds and live provider calls.

1. Copy `.env.cloudflare.example` to `.env.cloudflare`. Fill in the account ID, token, workers.dev subdomain label and a unique Worker name. This deployment enables KV and R2.
2. Register the OAuth App callback `https://<name>.<subdomain>.workers.dev/auth/github/callback`. Supply the numeric owner ID, OAuth client ID and secret, two persistent independent keys from `make keygen` and a dedicated reachable PostgreSQL URL with `sslmode=verify-full`. Keep the file private.
3. Run `make cloudflare` from the project root. This publishes the root Dockerfile on port 8080 with `/readyz` as the service check. The remote smoke test checks assets, readiness, signed-out routes and the OAuth redirect. Repeat with `node cloudflare/smoke.mjs https://<name>.<subdomain>.workers.dev`.
4. Complete GitHub consent and exercise the connected-repository steps above with a disposable application. The smoke test ends before consent. Verify that polling resumes after idle periods before using this hosting mode for unattended work.
