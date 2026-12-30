# Deployment and rollback contract

**Future application release contract.** The current [GitHub Actions and manual migration rollback](actions.md) path is independent of this design. The adjacent backend workflow inspected during assessment applies SQL and River migrations in a production environment. Its deploy step only emits a warning. It supplies no staging target, immutable artifact or verifier. The Launchpad repository's own publishing workflow builds a container and supplies no evidence that a service is running.

## Onboarding evidence

Record the service slug, repository ID, path, owning team, environments, target, deploy and restore workflow IDs, protected ref, review rules, artifact provider, retention policy, compatibility policy and verifier. Confirm workflow definitions and required input types at the protected ref. A service without restore support remains read-only. Archive obsolete services without removing history.

## Planned records

| Record | Constraint |
|---|---|
| service | Unique slug, repository FK, owner, optional monorepo path and archive time. |
| service_environment | Unique service and name. Stores workflow allowlist, target, protection policy and verifier identity. |
| release | Unique service, SHA, immutable artifact and spec revision. Include location, provenance, creation time and availability checks. |
| deployment_request | Actor, action, expected active deployment, target, reason, idempotency key, request ID and timestamps. A partial unique index permits one unresolved operation per environment. |
| deployment | Environment, release, request if local, source, GitHub run and attempt, external deployment ID, rollback target and original deployment. Deduplicate external identity within repository scope. |
| environment_state | One row per environment, active verified deployment, observed release, health, observation time and version for optimistic checks. |
| health_observation | Trusted source and observed release tied to the deployment and environment. Keep the evidence used for state changes. |
| background_job | Durable correlation ID, availability, attempts, lease expiry and safe error. Insert alongside the operation and audit records. |

## Proposed request protocol

1. The service page shows the current verified deployment, candidate artifact, spec, previous verification time, compatibility result and approval requirement. Require an explicit target, expected active deployment and reason. Require explicit production confirmation.
2. Resolve user, current membership, repository and environment grants. Reject unknown environments, unclassified effects, unapproved workflow refs, archived services, mismatched targets, missing artifacts and unknown migration compatibility. A rollback must target a previously verified deployment in that same service and environment.
3. After any external checks, lock the environment row briefly and compare the expected deployment and state version. Revalidate expiring evidence. Use an Idempotency-Key scoped to actor, action and environment. The same payload returns the original request. A reused key with different input or a conflicting operation returns 409.
4. Insert the request, audit entry and durable job in one transaction. Return 202 with request ID and status URL after commit. Use 403 for missing permissions, 422 for ineligible targets and 503 for unavailable prerequisites. Record denied attempts without secret values.
5. After commit a worker claims a lease, records dispatching and calls the approved workflow once. Include the request ID in the workflow input and reporting. On timeout or worker death after possible acceptance, keep the operation unresolved and correlate GitHub evidence before considering retry. Do not dispatch another target automatically.

## Shared workflow rules

Use a protected ref and typed inputs for service, environment, immutable artifact, spec revision and request ID. Validate identifiers against trusted configuration. Avoid shell interpolation of untrusted input. Use existing short-lived cloud credentials. Apply a common service/environment concurrency group to normal deploys, external deploys and restores. Retain GitHub environment reviewers and independently test overlapping workflow behavior before enabling execution.

For a normal deployment, build and publish the immutable artifact before rollout. For a restore, resolve and verify the exact saved artifact and compatible spec. Do not rebuild an old commit, move Git refs or reverse migrations. Wait for rollout, observe the running version, verify health, and report the results.

Authenticate reports with a short-lived GitHub Actions identity. Validate signature, issuer, audience, expiry, unique token ID, repository, workflow/ref, environment and service binding. Bind the run, attempt, request, artifact and observed version. Reject replay, incorrect service scope and mismatched evidence. Reconcile GitHub independently because the reporting step may never run.

## Outcome rules

| Evidence | Result |
|---|---|
| Build failed before rollout | Record failure. Preserve a previously verified active version only when no rollout occurred. |
| Waiting for a reviewer | Show the wait and leave the operation open. |
| Dispatch outcome uncertain | Show Unknown, retain the conflict guard and investigate correlation. |
| Workflow succeeded with missing or conflicting evidence | Keep runtime state Unknown or Degraded. |
| Observed target matches and health verification passes | Record a new verified deployment and update the active pointer atomically. |
| Partial rollout or failed health check | Record the failure and observation, alert the operator and require manual resolution. |

Production remains disabled until a real staging restore proves exact artifact identity and health, concurrency and replay tests pass, and the service owner approves retention, compatibility and recovery procedures.
