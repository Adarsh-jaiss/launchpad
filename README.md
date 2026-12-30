# Launchpad

Connect GitHub repositories with OAuth, monitor Actions runs and logs, approve CI workflows, dispatch jobs, rerun failures and cancel active runs. A dedicated staging migration workflow supports a read-only plan and separately confirmed database rollback. GitHub Actions executes the work. The [Cloudflare staging integration](docs/cloudflare.md) deploys Docker services behind a Worker, with optional KV caching, R2 assets and version restore. Live deployment and recovery testing remain open.

## Try the UI

Run `make demo` with Docker Compose and open [localhost](http://localhost:8080). The single preview container uses sample data and simulated actions. Under **Deployments**, choose `acme-corp/frontend` to explore release history. Stop it with `docker compose -f compose.preview.yml down` before starting the live stack.

With Go and Tailwind installed, `make ui` also creates a standalone `bin/launchpad.html` and `bin/cloudflare-kit.zip`.

## Connect your first repository

1. Register a GitHub OAuth App with callback `http://localhost:8080/auth/github/callback`.
2. Copy `.env.example` to `.env`. Set `GITHUB_OWNER_ID` to your numeric GitHub user ID and fill in `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET` and the two keys from `make keygen`.
3. Run `docker compose up --build` with a fresh dedicated database. Sign in at [localhost](http://localhost:8080/login), choose **Connect**, open the repository and choose **Manage Actions**.

See [setup and permission requirements](docs/getting-started.md), [Actions and database rollback](docs/actions.md) and the inactive [staging workflow example](examples/staging-rollback.yml). The existing GitHub App installation mode remains available for read-only monitoring.

## Track a monorepo

Open **Services → Register service** to assign a directory, team, workflow and GitHub environments. Follow the [service guide](docs/services.md) to keep histories separate and filter pipelines.

## Local preview and tests

Use Go 1.25+ and place the standalone Tailwind v4 CLI at `./tailwindcss`.

```sh
git clone https://github.com/adarsh-jaiss/launchpad.git
cd launchpad
make preview
```

Open [the local pipeline preview](http://127.0.0.1:8080/pipelines). Preview uses sample data and binds to loopback. Preview cannot send GitHub requests.

```sh
make test
make build
```

The build produces `bin/launchpad`. The original Go entry point remains `./cmd/dispatch`. Set `TEST_DATABASE_URL` to a disposable PostgreSQL database to run the integration suite.

## Cloudflare hosting

Follow the [custom domain and OAuth setup](docs/cloudflare.md#host-launchpad-at-launchpadsixteenlabsspace) for `launchpad.sixteenlabs.space`. With private settings configured, run `make cloudflare-verified` or start the manual deployment workflow. `make cloudflare-smoke` checks an existing deployment.

## Engineering guide

- [Product requirements](PRD.md) and [implementation status by requirement](docs/roadmap.md)
- [Architecture and routes](docs/architecture.md) and [design decisions](docs/decisions.md)
- [Workflow and rollback contract](docs/workflow-contract.md)
- [Configuration](docs/configuration.md), [operations](docs/deployment.md) and [security](docs/security.md)

Keep production workflows out of the allowlist until all P0 gates pass, including a verified staging restore. See [LICENSE](LICENSE) for Apache 2.0 terms.
