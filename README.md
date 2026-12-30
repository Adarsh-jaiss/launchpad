<p align="center">
  <img src="web/static/favicon.svg" width="72" height="72" alt="">
</p>

<h1 align="center">Launchpad</h1>

<p align="center">
  Monitor GitHub Actions across repositories, investigate failed jobs and review staging rollbacks in one dashboard.
</p>

<p align="center">
  <a href="#try-the-demo">Try the demo</a> ·
  <a href="docs/getting-started.md">Setup guide</a> ·
  <a href="docs/roadmap.md">Roadmap</a>
</p>

<p align="center">
  <a href="https://github.com/Adarsh-jaiss/launchpad/actions/workflows/ci.yml"><img alt="Go and PostgreSQL CI" src="https://github.com/Adarsh-jaiss/launchpad/actions/workflows/ci.yml/badge.svg?branch=open-source"></a>
  <a href="https://github.com/Adarsh-jaiss/launchpad/actions/workflows/container-smoke.yml"><img alt="Container smoke tests" src="https://github.com/Adarsh-jaiss/launchpad/actions/workflows/container-smoke.yml/badge.svg?branch=open-source"></a>
  <a href="LICENSE"><img alt="Apache License 2.0" src="https://img.shields.io/badge/license-Apache--2.0-5646df"></a>
</p>

GitHub Actions runs your workflows. Launchpad brings the run history, logs, service owners, and deployment controls together. When a build fails, you can inspect the exact attempt, retry the failed jobs, and follow the new attempt without losing the original logs.

**Cloudflare starts off for every user.** You can monitor GitHub workflows, view logs, review staging database rollbacks and run approved actions without a cloud account. This guide covers the `open-source` branch.

## Try the demo

With Docker Compose installed, run these commands in a terminal.

```sh
git clone --branch open-source https://github.com/Adarsh-jaiss/launchpad.git
cd launchpad
docker compose -f compose.preview.yml up --build -d
```

Open [localhost:8080](http://localhost:8080). The preview runs in one container with sample data and simulated controls. It needs no database, GitHub credentials, or Cloudflare account.

| In the sidebar | Try this |
| --- | --- |
| **Pipelines** | Filter by branch or status, expand a run, and inspect a job log. |
| **Services** | Open **Customer portal** to see its workflow and deployment history by environment. |
| **Rollbacks** | Compare a database plan with an applied migration. Filter by repository or actor. |
| **Integrations** | Choose **Enable Cloudflare → Try sample connection** to explore deployments with fixture data. |

Stop the demo before starting the live stack on the same port.

```sh
docker compose -f compose.preview.yml down
```

## Connect a GitHub repository

Choose the access model before you sign in. Each workspace uses its own PostgreSQL database.

| Access model | What GitHub grants | What Launchpad can do |
| --- | --- | --- |
| [OAuth App](docs/getting-started.md#connect-through-github-oauth) | The broad `repo` scope covers public and private repositories within your GitHub permissions. | Connect repositories, monitor runs, and manage approved workflows and staging releases. |
| [GitHub App](docs/getting-started.md#alternative-read-only-github-app-installation) | An organization can select repositories during installation. | Monitor the installation with read-only permissions and webhooks. |

**Choosing Connect in Launchpad does not narrow the OAuth token.** If GitHub must enforce a repository allowlist, use the read-only GitHub App mode. See [GitHub's comparison of the two app types](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/differences-between-github-apps-and-oauth-apps).

### Run locally with OAuth

1. [Register a GitHub OAuth App](https://github.com/settings/applications/new) with homepage `http://localhost:8080` and callback `http://localhost:8080/auth/github/callback`.
2. Copy `.env.example` to `.env` for a new workspace. Set `GITHUB_OWNER_ID` to your numeric GitHub user ID, then fill in `GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET`. Run `make keygen` and save both generated values in `.env`. Keep them private and stable across restarts.
3. Run `docker compose up --build -d`. Compose starts the Go app and PostgreSQL 16. The first startup applies the schema and grants the configured owner the admin role.
4. [Sign in locally](http://localhost:8080/login), select **Repositories → Connect multiple repositories** and review the list. Choose **Connect selected** to open Pipelines. For a single repository choose **Connect**. Open a connected repository. Choose **Manage Actions** to review a workflow before enabling it.

If a sign-in expires, start again at **Sign in** in the same browser profile. See [sign-in troubleshooting](docs/getting-started.md#troubleshoot-github-sign-in) and [additional user roles](docs/getting-started.md#grant-additional-roles-or-the-first-github-app-role).

## Check a rollback

Open **Rollbacks** to see the latest 100 requests recorded by Launchpad. Filter by repository, then search the results by version, author or outcome. **Database plan** previews a change. **Database apply** is a separate request. Follow the GitHub run to verify the outcome. Workflows started directly in GitHub appear in **Pipelines**.

## Manage workflows and releases

- **[GitHub Actions](docs/actions.md)** — Review a workflow at a specific revision. Dispatch supported inputs, rerun an eligible attempt, retry failed jobs, or cancel an active run. Launchpad records the request and checks the result in GitHub.
- **[Monorepo services](docs/services.md)** — Assign an owner, directory, workflow, and GitHub environments to each service. Filter pipelines and inspect deployment reports by environment.
- **[Cloudflare staging](docs/cloudflare.md)** — Deploy Docker services behind a Worker, optionally cache public files in KV and serve assets from R2. Check the release ID, Worker version, and service health before restoring a recorded version.
- **[PostgreSQL rollback](docs/actions.md#staging-database-rollback)** — Run a read-only plan and separately confirm a single reversible staging migration through a reviewed workflow. The [example](examples/staging-rollback.yml) is inactive until you adapt and install it in your repository.

Restoring a Worker leaves PostgreSQL, KV, and R2 unchanged. Keep production workflows outside the allowlist until the [release and recovery checks](docs/roadmap.md#release-evidence-still-required) pass.

## Optional Cloudflare connection

Choose **Integrations → Enable Cloudflare** to verify your account ID. Launchpad discards the verification token. In **Deployments**, choose a connected repository, authorize workflow updates, then enter your deployment token, Docker services, routes, optional KV and R2 settings and per-service environment variables.

**Commit and deploy** adds the reviewed workflow and scripts directly to the repository’s protected default branch and queues its first staging deployment. Existing branch rules and approvals apply. Admins can add, replace and remove [GitHub environment secrets](docs/cloudflare.md#runtime-settings-and-storage) here. Values stay hidden and edits apply on the next deployment. **Turn off Cloudflare** disables your integration while GitHub monitoring continues.

### Host Launchpad on Cloudflare

The [hosting guide](docs/cloudflare.md#host-launchpad-at-launchpadsixteenlabsspace) covers a custom domain, GitHub OAuth callback, external PostgreSQL, and Worker secrets. After configuration, `make cloudflare-verified` runs local checks and publishes Launchpad. To check the existing `launchpad.sixteenlabs.space` deployment without publishing, run `make cloudflare-status`.

## Develop locally

Launchpad uses Go, PostgreSQL, server-rendered templates, HTMX, and Tailwind CSS. For local builds, install Go 1.25+ and the standalone Tailwind v4 CLI at `./tailwindcss`. Docker builds compile the stylesheet inside the build.

| Command | Result |
| --- | --- |
| `make preview` | Start the sample Go server on loopback. |
| `make ui` | Export the offline preview and workflow kit to `bin/`. |
| `make build` | Build `bin/launchpad` from `./cmd/dispatch`. |
| `make test` | Run Go race tests and vet. Set `TEST_DATABASE_URL` to a disposable database for PostgreSQL integration tests. |
| `make verify-host` | Exercise disposable PostgreSQL, both Docker images, the UI, and the OAuth redirect with fixture credentials. |

[Architecture](docs/architecture.md) · [Design decisions](docs/decisions.md) · [Configuration](docs/configuration.md) · [Operations](docs/deployment.md) · [Requirements](PRD.md) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md) · [Apache 2.0](LICENSE)
