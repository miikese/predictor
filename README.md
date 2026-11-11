# BetPredictor

BetPredictor is a football intelligence platform. Phase 1 provides league-agnostic fixture ingestion, normalized PostgreSQL storage, CSV historical-data imports, provider health and quota monitoring, and a mobile-first match dashboard.

No prediction models are implemented yet. Forecasting begins in Phase 2 after approval.

## Start locally

```sh
cp .env.example .env
docker compose up -d --build
curl localhost:8080/health
```

Open <http://localhost:8080>. No provider key is required: the application starts in CSV mode and clearly reports that no live provider is configured.

## Live providers

Set either or both variables in `.env`:

```dotenv
FOOTBALL_DATA_API_KEY=
API_FOOTBALL_API_KEY=
```

football-data.org is primary. API-Football is optional and enforces a persisted maximum of 100 real requests per UTC day. Cached responses do not consume the internal budget.

Probe the actual access granted by configured keys with the minimum two calls per provider:

```sh
docker compose run --rm backend provider-probe
```

The report lists returned leagues, current-season availability, today's fixture count, and reported remaining quota.

## Import historical CSV data

football-data.co.uk-style:

```sh
docker compose run --rm \
  -v "$PWD/data:/imports:ro" backend import-csv \
  --file /imports/results.csv \
  --league "Nigeria NPFL" \
  --country Nigeria \
  --country-code NG \
  --season 2025
```

Supported columns include:

- football-data.co.uk: `Date`, `Time`, `HomeTeam`, `AwayTeam`, `FTHG`, `FTAG`.
- openfootball CSV: `Date`, `Team 1`, `Team 2`, `FT`, and optional `Round`.

Date-only records are stored with `kickoff_precision=date` and shown as “Time unavailable”; the application does not invent a kickoff time. CSV files must be lawfully obtained—no website scraping is used or supported.

## Commands

```sh
docker compose run --rm backend sync
docker compose run --rm backend provider-probe
docker compose run --rm backend import-csv --help
go test ./...
pytest
golangci-lint run
ruff check .
```

See [architecture](docs/architecture.md), [database](docs/database.md), [API](docs/api.md), and [deployment](docs/deployment.md) documentation.

## Disclaimer

Forecasts added in later phases will be estimates, not guaranteed outcomes. If you gamble, do so responsibly and only where legal. Never risk money you cannot afford to lose.
