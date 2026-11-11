# REST API

All API responses use `data`, optional `meta`, and optional `error` fields.

## `GET /health`

Process liveness. Returns HTTP 200 without requiring an active provider.

## `GET /ready`

Checks PostgreSQL connectivity.

## `GET /api/v1/matches?date=YYYY-MM-DD`

Returns stored matches for the configured application timezone. Scores are nullable and `kickoff_precision` is either `time` or `date`.

## `GET /api/v1/coverage`

Returns every discovered or imported league, per-provider capability flags, stored match count, current season, and available date range.

## `GET /api/v1/status`

Returns whether a live provider is configured and the health/quota state of every provider. Keyless mode returns a successful response with the explicit message “No live provider configured. CSV-imported data remains available.”
