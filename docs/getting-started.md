# Getting started

Use Go 1.25+, PostgreSQL 16+ and the standalone Tailwind v4 executable at `./tailwindcss`. Docker builds compile styles inside the image build. The browser uses HTMX 2.0.4 from unpkg.com.

## Local preview

With Docker Compose, use `make demo` to serve a standalone sample at [localhost](http://localhost:8080). Stop the demo with `docker compose -f compose.preview.yml down`. To export the same sample locally, run `make ui` and open `bin/launchpad.html`.

For the Go preview server run the following commands.

```sh
git clone --branch open-source https://github.com/adarsh-jaiss/launchpad.git
cd launchpad
make preview
```

Open [Pipelines](http://127.0.0.1:8080/pipelines). The sample UI uses no database or GitHub credential. Live filters, SSE and downloads require a live connection. The preview binds to loopback and refuses `PRODUCTION=true`.

## Connect through GitHub OAuth

1. Create a [GitHub OAuth App](https://github.com/settings/applications/new). Use `http://localhost:8080` as the local homepage and `http://localhost:8080/auth/github/callback` as the callback. For hosted use the HTTPS origin configured as `BASE_URL`. See [GitHub OAuth authorization](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/authorizing-oauth-apps).
2. Verify your numeric GitHub ID, for example with `gh api user --jq .id` from the intended account. Copy `.env.example` to `.env`. Keep `GITHUB_AUTH_MODE=oauth`, set `GITHUB_OWNER_ID` to that ID and supply the OAuth client ID and secret. Generate and save the two independent keys from `make keygen`. Leave the GitHub App installation fields blank.
3. Start with a fresh dedicated database. Run `docker compose up --build` or `make db` followed by `make run`. The first OAuth workspace bind assigns the configured owner the admin role once. Reusing a database bound to another owner or an App installation is refused. Use a separate database or Compose project for each workspace.
4. Visit [login](http://localhost:8080/login). Review the broad `repo` scope before signing in. Select **Repositories → Connect**, open the connected repository and select **Manage Actions**. Only active sessions refresh connected repositories. Allow the first backfill time to finish.
5. Follow [workflow approval and staging rollback](actions.md). Test a harmless workflow on a nonproduction repository first. Other people need explicit role bindings as described below.

## Monitor repositories and review rollbacks

In **Repositories**, connect a single repository or expand **Connect multiple repositories**. Review the list before selecting all. It includes private and organization repositories across pages. Only checked repositories are added. A change in access can require you to refresh the list before saving. Future repositories need separate selection.

Open **Pipelines** to see workflow attempts across your connections. Filter by repository, branch, workflow, service, status or date. Open a run to inspect its jobs and logs. Initial synchronization happens in the background while a user is signed in.

Open **Rollbacks** to check the latest 100 staging requests in scope. Select a repository to narrow the query. The text filter searches the displayed results. Each plan and apply has its own state and reason. Follow **Review workflow** for approval details or open the recorded GitHub attempt. Check the actual schema before taking further action. The view covers requests made through Launchpad. Workflows started elsewhere are visible in Pipelines.

**Integrations** shows your signed-in GitHub account. Cloudflare starts off and is optional. See [how to connect a Cloudflare account](cloudflare.md#enable-cloudflare).

## Troubleshoot GitHub sign-in

Normal GitHub sign-in requests the `repo` scope. A separate **Authorize workflow updates** prompt requests [`workflow`](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps) only when an admin begins [Cloudflare workflow installation](cloudflare.md#deploy-a-connected-repository). **Connect** selects which repositories Launchpad monitors after sign-in. It cannot narrow the OAuth token. To select repositories at installation time, use the [GitHub App installation option](https://docs.github.com/en/apps/using-github-apps/installing-a-github-app-from-a-third-party) in the read-only mode below.

If GitHub disables **Authorize**, check the account and any restriction shown on GitHub. Launchpad cannot enable GitHub's button. For an expired or missing state cookie, close older sign-in tabs, open `/login` and start a fresh attempt. Finish within five minutes in the same browser profile with first-party cookies enabled. Refreshing a callback URL cannot recover the original cookie. Check that the login hostname and scheme match `BASE_URL` and the registered callback exactly.

## Alternative read-only GitHub App installation

Set `GITHUB_AUTH_MODE=app` and use a separate database. This mode uses installation reconciliation and webhooks. The execution routes are exclusive to OAuth mode.

1. Register a GitHub App for a test organization. Set the callback to `BASE_URL/auth/github/callback`. For local sign-in, the default is `http://localhost:8080/auth/github/callback`.
2. Grant repository Metadata and Actions read and organization Members read. Install on approved repositories. Record the numeric organization and installation IDs. Use the App client ID, client secret and a mounted private key. See [GitHub App user authorization](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-user-access-token-for-a-github-app).
3. Configure JSON webhooks at the reachable HTTPS URL ending in `/api/v1/webhooks/github`. Subscribe to **Workflow runs** only for this phase. Generate an independent webhook secret with `openssl rand -hex 32` and configure it on both ends. If GitHub cannot reach your development server, periodic sync still reads run history.
4. Copy the template and fill the [configuration](configuration.md). Run the application against its own local database.

```sh
cp .env.example .env
make keygen
# Fill .env, including the generated keys and the App details.
make db
make run
```

For the containerized GitHub App use `docker compose -f docker-compose.yml -f compose.app.yml up --build` instead of the last two commands. The absolute key file must be readable by the container's nonroot account. Keep it outside the checkout. The default Compose database and passwords are exclusively for local development.

## Grant additional roles or the first GitHub App role

After startup creates the tables, use a separate terminal and connect to the dedicated database. Replace 123456 with a verified numeric GitHub user ID. Start with a viewer.

```sh
docker compose exec postgres psql -U launchpad -d launchpad
```

```sql
INSERT INTO role_bindings (github_user_id, role) VALUES (123456, 'viewer');
```

The binding does not require a prior login. Other available roles are `developer`, `production_operator` and `admin`. Grants are operator-managed until the settings interface is implemented. Delete the binding to revoke platform access. The next protected request rechecks it.

Visit `/login`, sign in, check `/api/v1/me` and compare the repository IDs to the expected connected IDs in OAuth mode or installation scope in App mode. Inspect a test run under `/pipelines`. Check that a second user without a role is denied and that a private repository outside the first user's scope returns 403.

## Development checks

```sh
make test
make build
```

Set `TEST_DATABASE_URL` to a disposable PostgreSQL database with schema creation privileges for the database suite. The tests use unique schemas and remove them after execution. Without that variable the integration tests skip. The pull-request workflow supplies PostgreSQL 16.
