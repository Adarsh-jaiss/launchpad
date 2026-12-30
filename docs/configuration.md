# Configuration

The application reads environment variables and fills empty values from a simple local `.env` file. Use separate random values for all secrets. Keep the private key in an external file.

| Setting | Live server behavior |
|---|---|
| DATABASE_URL | Dedicated PostgreSQL connection string. Takes precedence over individual fields. Use TLS with verified host identity for hosted deployments. |
| DB_HOST, DB_USER, DB_NAME | Required together when DATABASE_URL is absent. DB_PORT defaults to 5432. DB_PASSWORD is optional and DB_SSLMODE defaults to disable for local use. |
| GITHUB_AUTH_MODE | `oauth` in the sample enables GitHub OAuth App repository connections and controls. Omission defaults to `app` for existing installations. |
| GITHUB_OWNER_ID | Required in OAuth mode. Positive numeric GitHub ID of the initial workspace admin. Changing this does not transfer an existing database. |
| GITHUB_CLIENT_ID, GITHUB_CLIENT_SECRET | Credentials from the selected OAuth App or GitHub App. Both required. |
| GITHUB_ORG, GITHUB_ORG_ID | App mode only. Required login and immutable numeric ID. |
| GITHUB_INSTALLATION_ID | App mode only. Positive installation ID bound to the database. |
| GITHUB_PRIVATE_KEY_FILE | App mode only. Path to an externally mounted RSA private key in PEM format. |
| GITHUB_WEBHOOK_SECRET | App mode only. Required independent random value of at least 32 bytes. |
| BACKFILL_DAYS | Rolling Actions reconciliation window from 1 to 180 days. Default 30. This setting never deletes records. |
| ENCRYPTION_KEY, SESSION_SECRET | Separate base64 values decoding to 32 bytes. Generate with `make keygen`. Required in production. Development generates ephemeral keys if omitted, invalidating old sessions and tokens after restart. |
| SESSION_MAX_AGE | Lifetime in seconds, 1 through 2592000. The example selects eight hours. The inherited default is 30 days. |
| PORT, BASE_URL | Default 8080 and http://localhost:8080. Provide the exact HTTPS origin without trailing slash, path, query or credentials. HTTP is limited to localhost or 127.0.0.1 in development. |
| PRODUCTION | Set true in hosted environments. Enforces HTTPS origin and persistent keys, disables preview. Does not enable workflow execution. |
| DEV_PREVIEW | True starts loopback fixtures without live dependencies. Default false. |
| LOG_LEVEL | debug, info, warn or error. Default info. |
| TEST_DATABASE_URL | Test-only connection string for a disposable database. |

The private key and webhook secret must never be added to the image, templates, log fields or Git history. Local Compose overrides the application's database URL to use its own PostgreSQL container and the optional `compose.app.yml` overlay mounts the GitHub App key at `/run/secrets/github-app.pem`.
