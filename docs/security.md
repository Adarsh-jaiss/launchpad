# Security

## Reporting a Vulnerability

If you discover a security vulnerability in Launchpad, please report it responsibly.

!!! danger
    **Do not open a public GitHub issue for security vulnerabilities.**

Instead, please email security concerns to the project maintainers. Include:

- A description of the vulnerability
- Steps to reproduce the issue
- Any potential impact

We will acknowledge receipt within 48 hours and provide a timeline for a fix.

## Supported Versions

Security updates are applied to the latest release only.

## Security Considerations

Launchpad handles sensitive data including GitHub user tokens and webhook payloads. The following measures are in place:

- **Token encryption**: GitHub user tokens are encrypted at rest using AES-256 (configurable via `ENCRYPTION_KEY`)
- **Session security**: Sessions use signed cookies via `gorilla/securecookie` (configurable via `SESSION_SECRET`)
- **Minimal attack surface**: The production binary runs on a distroless container image as a non-root user
- **No client-side secrets**: All GitHub API calls are made server-side

## Deployment Recommendations

- Always set `ENCRYPTION_KEY` and `SESSION_SECRET` explicitly in production (use `make keygen`)
- Use HTTPS in production (set `BASE_URL` to your HTTPS URL)
- Restrict network access to the PostgreSQL instance
- Regularly rotate OAuth tokens and session secrets

## Current authorization boundary

Review the [identity and scope flow](architecture.md) and [decision record](decisions.md) before exposing any new handler. The GitHub App installation is read-only. OAuth App access uses the broad `repo` scope and an explicit per-user repository selection. Check role and current repository access on every request. Verify organization membership in installation mode. See [workflow policy and limitations](actions.md). Every cookie-based write must enforce origin checks. Operations that can affect production must remain disabled pending the [release gates](roadmap.md).

Cloudflare is opt-in. The separate [workflow grant](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps) applies to the OAuth token and can cover other repositories. Disabling Cloudflare in Launchpad leaves GitHub authorization and secrets intact. Restrict who can modify protected branches, edit workflows, approve environments and manage secrets. GitHub administrators retain their native permissions. Review every Dockerfile and dependency before trusting it with runtime values.

Exclude form bodies, authorization headers and OAuth callbacks from proxy logs and tracing. The setup and secret editor receive plaintext over HTTPS and seal values for GitHub. Keep recovery copies in a trusted vault. Credential retirement includes old Worker versions and active containers. See [rotation and recovery](cloudflare.md#runtime-settings-and-storage).

The current runtime database role can own tables. Apply separate runtime and maintenance roles before production. Review third-party scripts, restrict egress and enforce retention for private webhook bodies. Session removal and admin revocation are audited. The complete privileged-action audit and export contract is still pending.
