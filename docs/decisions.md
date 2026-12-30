# Architecture decision record

Entries 1–9 cover the monitoring foundation. Entries 10–12 cover future deployment gates. Entries 13–16 record the OAuth and Actions implementation. Entries 17–20 cover preview and Cloudflare staging. Entries 21–22 cover the service registry. Update a decision and its test evidence in the same change when its assumptions change.

## 1. Extend the existing application

The PRD calls for a single deployable unit and reuse of working features. Keep Go 1.25, net/http, go-github, pgx, structured slog logging, Go templates, HTMX and Tailwind. New packages stay under `internal`. Use the module `github.com/adarsh-jaiss/launchpad`, the product label Launchpad and the existing command path `cmd/dispatch` so established Go build commands still work. The Makefile and container name their output launchpad.

## 2. Remove the inherited privileged surface

Sign-in alone could previously reach environment edits, secrets, exports and unclassified dispatch. Removing route registrations and links prevents direct calls as well as UI actions. Keep preview isolated on loopback with mock handlers. Preserve read-only per-repository Actions screens. Terraform parsers can remain independently tested without granting any runtime permissions.

## 3. Split user and installation credentials in App mode

Use [GitHub App authorization with PKCE](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-user-access-token-for-a-github-app) for people. Check [the user's installation repository list](https://docs.github.com/en/rest/apps/installations#list-repositories-accessible-to-the-user-access-token) for current scope. Background reconciliation uses an [App JWT](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/obtaining-a-json-web-token-jwt-for-a-github-app) signed by a mounted RSA key and an installation token restricted to Actions and metadata reads. Serialize refresh, refresh a minute early and discard the token after a failed pass. Only encrypted user tokens persist. Expired user grants require another sign-in.

## 4. Default to denial

An operator must explicitly grant a role to a numeric GitHub identity. Verify active organization membership in App mode. Check role and accessible repositories on every protected request. This avoids granting log access through an organization name, bookmark or guessed URL. It costs GitHub calls and makes the full latency budget uncertain. Measure that cost before introducing authorization caching. Any cache must handle revocation and revalidate on privileged actions. Team and environment grants remain future work.

## 5. Preserve server sessions and enforce browser boundaries

Use separate keys for token encryption and cookie authentication. Use HttpOnly, SameSite=Lax and Secure on HTTPS. Enforce an HTTPS base origin outside local development and match Origin for writes. The webhook path uses signature validation independently of browser cookies. Rotate the session cookie name to invalidate inherited browser sessions. Revoke sessions server-side and disable HTMX history snapshots of authenticated pages.

## 6. Keep one isolated PostgreSQL database

The single-organization deployment has one set of role bindings and one installation. A singleton row prevents accidentally serving data across installations. The local Compose volume is separate from legacy Dispatch data. Keep embedded, contiguous, forward-only migrations to preserve version 001. Serialize the startup check and DDL with a transaction-scoped advisory lock. Roll back on incompatible versions. Readiness checks schema compatibility independently of GitHub. Restrict production database ownership before enabling privileged actions.

## 7. Use the delivery row as the job

The current job performs only short local SQL writes. One unique delivery row fulfills both durable receipt and scheduling. A single transaction and savepoint support failure accounting and crash recovery without a broker or a second job table. Use [GitHub's signature protocol](https://docs.github.com/en/webhooks/using-webhooks/validating-webhook-deliveries) and reject unsupported event kinds explicitly. GitHub mutations use a separate durable request table and expiring lease. Holding a row lock over network I/O is prohibited.

## 8. Reconcile reads and protect terminal attempts

Store activity by repository ID, run ID and attempt so renames and reruns preserve history. Keep unknown states explicit. A stale or late event cannot reopen a terminal attempt. Periodic REST reads can correct the terminal metadata. A data-free SSE signal invalidates the browser snapshot. Scope is applied again when that snapshot is fetched. The initial implementation favors one bounded worker and one serial sync loop in a single instance. Add leader election or job leasing before horizontal scaling.

## 9. Minimize untrusted output

The UI escapes log text, removes terminal controls and uses DOM text nodes for search. A separate token-free HTTPS client fetches signed log locations on approved storage host suffixes. Redirects are disabled and errors omit URLs. Preview is limited to 512 KiB and 2,000 lines, with a 10 MiB download cap. Oversized logs link back to GitHub. Webhook bodies can contain private metadata, so access and retention require controls even though logs are never stored.

## 10. Planned immutable deployment identity

A repository may contain multiple services. Each service owns immutable releases and independent environments. Identify a release by the service, full SHA, immutable provider artifact and spec revision. Separate the requested release, attempt outcome, observed release and active verified release. Use a trusted runtime observation before publishing Healthy. Record Unknown or Degraded when rollout evidence conflicts.

## 11. Planned execution and rollback coordination

Classify the effect of each workflow at a protected ref before checking scoped permissions. All production paths, including generic rerun and cancel, require a production operator or admin and the GitHub environment's existing rules. Reserve a service/environment operation transactionally. Pair the reservation with shared workflow concurrency for external deployments. Reconcile ambiguous dispatch by request ID. A retry without proof of nonacceptance could deploy twice.

## 12. Planned audit and recovery

Every new privileged operation needs a durable actor, correlation ID and safe request, denial and final outcome. Only a separate maintenance identity should remove expired audit history. Before production, verify backup restoration, the manual emergency procedure and exact-artifact restoration in staging. Existing GitHub workflows must remain independent when this application is offline.

## 13. Offer a standalone OAuth App

The immediate product is a GitHub CI/CD workspace across personal and organization repositories. GitHub App installation remains useful for read-only organization monitoring. The OAuth path removes the private key, webhook ingress and single-organization dependencies. It trades those for a broad `repo` grant, explicit connection selection and user-authorized polling. Do not request the `workflow` scope for editing YAML. The owner is an operator-supplied numeric ID, avoiding a race to claim the first login. A new mode or owner needs a separate database. Per-user connection IDs let disconnect invalidate pending sends.

## 14. Approve workflow effects explicitly

A GitHub write permission alone says nothing about a workflow's effects. An admin with repository administration rights reviews each workflow and classifies it. Pin the approval to its file blob and default branch. Pin each action to the head visible during review. Validate input names and values against the fetched schema. A moving branch still has a dispatch race. Keep protected branch rules, reviewed dependencies and GitHub environment gates. Compare the actual run identity and SHA before declaring success. Migration workflows must check the revision before touching a database.

## 15. Separate acceptance from execution

Write an idempotent request and audit event atomically. A partial unique index prevents parallel submissions even from different sessions. Allow cancellation independently of active execution. Record `sending` before external I/O. A lost response or crash may leave a workflow running, so stale sends remain locked for investigation. An unavailable worker delays the queue. A five-minute deadline prevents new sends long after an operator's review. This approach sacrifices automatic recovery of uncertain writes to avoid duplicate effects. The request ID and observed run and attempt support reconciliation.

## 16. Isolate migration rollback

The updated scope adds a manual staging database rollback. It remains separate from application releases. Require an explicit operator, fresh successful plan, same revision and version pair, typed confirmation, single-use plan and GitHub environment gate. No generic migration replay or automatic downgrade. The example uses one transaction for a single reversible PostgreSQL step. Each repository owns its ledger, migration tool, isolation, backups and semantic checks. For migration requests, Launchpad records GitHub conclusions only.

## 17. Use the same templates for preview and live pages

The Go preview router supplies isolated fixtures. The offline export follows internal links, embeds the rendered pages, CSS and JavaScript and provides simulated controls. Docker exposes this export in the preview target. The live target runs the Go binary as a non-root user and keeps durable state in PostgreSQL. A preview demonstrates navigation without an OAuth grant. It provides no evidence of a successful deployment.

## 18. Keep deployment permissions with the repository

The OAuth admin installs an exact workflow kit and a GitHub environment secret. Launchpad checks the protected branch, environment and kit before dispatch. Migration 006 reserves one active project per repository. A pending policy cannot deploy until the secret upload succeeds. Disconnecting revokes local authorization and leaves external resources under the owner's control. The token entry page loads only first-party JavaScript.

## 19. Observe a release after the run finishes

GitHub success alone cannot establish which version is serving traffic. The workflow and Launchpad both check the public release ID and each service's health. Launchpad records the observed Worker version against the request. A restore uses the prior recorded version and checks the expected current release to detect drift. The staging lock covers deployments, restores and migration plans and applies. Unknown outcomes retain the lock. Independent artifact verification remains a production gate.

## 20. Scope routing and static data to a release

Use a Worker as the shared entry point with one Durable Object binding per service and a release-specific object name. Keep container files ephemeral. Use release-prefixed R2 objects and short-lived KV entries so successive deployments do not share static cache keys. This requires retaining assets during the rollback window. Application data needs a separate compatibility policy and backup plan. See [Cloudflare staging](cloudflare.md).

## 21. Separate service monitoring from execution rights

Migration 007 stores service identity by numeric repository ID and a stable slug, with revision checks on edits. Admin writes require an active connection, workspace admin role and current GitHub repository admin access. PostgreSQL enforces workflow membership in the same repository. Workflow associations filter all attempts by ID. The path and team are descriptive. Workflow execution still requires its own approval. The audit trigger records actor, action, service and revision in the same transaction.

## 22. Keep GitHub deployment reports separate from observed releases

Each repository and GitHub environment pair belongs to at most one service, including archived services. A shared environment alone cannot reliably identify which monorepo service changed. The OAuth poller leases a due environment, reads a bounded window outside the transaction and applies a complete snapshot under the same lease. A newer reported timestamp and status ID prevent a delayed result from regressing state. Failed checks retain prior data. The registry excludes GitHub payloads, log URLs and target URLs. These reports never update the Cloudflare release table. See [coverage limits](services.md).

## 23. Bind rollback to the observed Worker version

The application release ID can stay constant while a different Worker version is serving requests. Resolve the last successful observation, compare both identifiers with the live endpoint and pass the expected version to the protected workflow. Repeat the comparison before Wrangler runs. This narrows the race with external deployments. It cannot atomically prevent another operator from deploying during rollback. The on-demand check uses the stored project and sends no credentials. It never changes recorded observations. Restore history resolves the original deployment's source commit separately from the workflow revision.

## 24. Use one HTTPS origin for self-hosted Launchpad

The Worker route, application base URL, session origin check, OAuth callback and remote verification must refer to the same public hostname. The self-hosted path accepts the custom domain from operator settings. Connected repository inputs cannot set this hostname. Check active zone ownership and conflicting bindings before provisioning. Preserve existing DNS records on a conflict. The hosted verification workflow uses a separate environment, gates deployment on backend and container tests and exposes credentials only during publishing. See [Cloudflare hosting](cloudflare.md).

## 25. Verify the running release independently of publishing

A successful upload can leave a running service even when the publishing machine cannot resolve its hostname. Report the failed verification stage and preserve the release ID so an operator can repeat the read-only check without creating another version. Require an HTTP 200 response, valid identifiers, a true check for every configured service and a match for each requested identifier. Never log raw probe bodies. An explicit edge address is limited to the standalone diagnostic and keeps hostname verification enabled. Deployment and rollback always use ordinary DNS.

## 26. Normalize the GHCR image reference in each job

GitHub preserves owner and repository capitalization. The publish workflow lowercases the entire repository path in both the platform builds and the separate manifest job. BuildKit digest outputs, Docker metadata, manifest sources and inspection all use the resulting reference. The original repository name and GitHub login stay unchanged.

## 27. Recover from expired GitHub sign-in attempts

A missing, stale or unreadable state cookie ends the authorization attempt before token exchange. Redirect to a clean retry page, keep newer cookies intact, suppress referrer details and require a fresh user action. Preserve the five-minute expiry and PKCE verification.

## 28. Reuse current GitHub permissions within each request

Keep a single database read for identity, role, repository IDs and optional account after session validation. Render the sidebar with the same authorized IDs and canonical GitHub names used by the page. Refresh it after a connection change. Bulk connection accepts only IDs shown in the submitted selection and still accessible on GitHub. One insert preserves existing sync cursors and prevents partial connections.

## 29. Enable Cloudflare only after account verification

A nullable account ID is the per-user feature flag. It prevents an enabled state with missing credentials or an unverified account. Verification checks the Workers subdomain and drops the token. The user must opt in separately from the operator who hosts Launchpad. Project deployment tokens continue to live in protected GitHub environments. Disabling the integration clears only that user's link. The worker checks the current link on new sends and continues observing jobs already dispatched.

## 30. Show evidence of rollback requests

Use the durable request history to distinguish a successful plan, an attempted database change and a provider restore. Listing a plan as a completed rollback would misrepresent the database state. Resolve names against the current repository scope. Limit restores to the linked account. Keep ordinary GitHub runs in Pipelines because the workflow name alone cannot prove a rollback.

## 31. Verify placement independently from routing

The Sixteen Labs database is in Singapore. Request nearby Worker and Durable Object placement on each new host release and verify the actual country from the container environment. Treat missing placement evidence as unverified. Do not replace a running release solely because of a probe failure. Connected projects keep their own default routing. See [placement checks](cloudflare.md#check-container-placement).

## 32. Ask for workflow permission at installation

Limit the [GitHub workflow grant](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps) request to an explicit administrator action after Cloudflare opt-in. Ordinary monitoring continues with the existing scope. Bind the return from GitHub to the actor and connected repository, then check the destination again at publication. GitHub scopes can cover many repositories, so the local checks remain necessary.

## 33. Publish one reviewed commit on the current default branch

Derive the [commit target](https://docs.github.com/en/graphql/reference/git) from the repository and require the exact head seen by the administrator. Add only missing files from the embedded kit. Reuse identical paths and stop on conflicts or incomplete trees. This supports direct installation where permitted and a reviewed merge where required. Keep branch protections and existing environment reviews intact. Separate GitHub calls and PostgreSQL writes can fail independently. Enable dispatch only after checking the resulting commit, environment and uploaded secret names. A failed setup can leave changes on GitHub.

## 34. Manage one GitHub secret per service variable

Use [GitHub environment secrets](https://docs.github.com/en/rest/actions/secrets) as the source of runtime values. Separate keys allow independent replacement and removal without a plaintext copy of other values. Namespace keys by policy and service to avoid accidental inheritance on reconnect. A bounded list of 32 lookups keeps unrelated secrets out of the publishing step. Use per-value Worker bindings to stay within the [per-variable size limit](https://developers.cloudflare.com/workers/platform/limits/). The editor shows only service assignments and names. Deployment token rotation rechecks the account. An earlier Worker version can still have earlier values, so revoke retired credentials at their issuer.
