# Actions monitoring

The Pipelines page lists authorized attempts from signed events and GitHub reconciliation. Filter by repository, status, branch, workflow, actor and UTC day range. Search by title, repository, workflow, SHA or run ID. The address bar preserves the filters. Timestamps use browser local time with UTC in the tooltip. Expand an attempt to fetch jobs and steps with the current user's credentials.

GitHub determines log availability. Search and copy operate on the visible text. The preview keeps up to 2,000 lines and 512 KiB. Downloads contain sanitized text up to 10 MiB. For a larger log or an unsupported storage host, follow the run link to GitHub. The application stores no log body.

The inherited repository Observability screen queries GitHub directly for a sample of up to 100 runs from the past 30 days. It may query workflow usage as well. Availability depends on GitHub permissions. Treat these summaries as a sample. The pipeline feed has separate historical coverage and tracks attempts independently. Neither screen certifies a runtime version or healthy service.

See [architecture](architecture.md) for the live API filters and [operations](deployment.md) for stale data diagnostics.
