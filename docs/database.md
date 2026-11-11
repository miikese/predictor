# Database

Phase 1 domain tables:

- `data_providers`: configuration state, health, persisted request budget and quota headers.
- `leagues`: canonical competitions, provider references and per-provider field coverage.
- `teams`: canonical teams and provider references.
- `matches`: fixtures/results with UTC timestamps, nullable scores and kickoff precision.
- `provider_sync_logs`: auditable ingestion attempts and counts.
- `league_season_coverage`: provider-specific accessible, refused, and unavailable historical seasons with observed match counts.
- `model_versions`: reserved version registry for approved prediction phases.
- `predictions`: immutable prediction records; intentionally empty in Phase 1.

`schema_migrations` is migration-runner metadata rather than a product-domain table.

All missing values use `NULL` or an explicit unknown status. A missing result is never stored as 0–0. Cross-provider records merge through canonical normalized identities and retain provider reference JSON.

The prediction table rejects updates and deletes with a database trigger.
