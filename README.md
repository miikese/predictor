# BetPredictor

BetPredictor is an independent football intelligence platform and personal analyst desk. It provides league-agnostic fixture ingestion, normalized PostgreSQL storage, historical-result backfills, provider health/quota monitoring, calibrated Dixon–Coles forecasts, daily strongest-forecast rankings, traceable match analysis, and live accuracy/calibration reporting. Phase 3 feature candidates did not improve Dixon–Coles, so model version 1.1.0 publishes Dixon–Coles directly while retaining Poisson and Elo components for traceability.

## Start locally

```sh
cp .env.example .env
docker compose up -d --build
curl localhost:8080/health
```

Open <http://localhost:8080>. No provider key is required: the application starts in CSV mode and clearly reports that no live provider is configured.

## Setting up after a fresh clone

If the Docker CLI is installed but the system daemon is unavailable to your user, run the repository helper in a separate terminal:

```sh
cd /path/to/predictor
./scripts/dev-docker.sh
```

The helper first uses a working system Docker daemon when one is available. Otherwise it installs pinned RootlessKit 2.3.5, the Docker 28.2.2 rootless helper, and Docker Compose 2.40.3 under your home directory, verifies their checksums, creates a `betpredictor-rootless` Docker context, and starts the daemon. Its binaries, cache, runtime state, logs, and Docker data all remain under `$HOME`; it does not require `sudo` or write runtime data to `/tmp`.

Leave that terminal open while using the stack. In another terminal, verify the setup and start the application:

```sh
docker info
docker compose version
docker compose up -d --build
curl localhost:8080/health
```

The helper requires the host Docker engine/client, `curl`, `tar`, `sha256sum`, unprivileged user namespaces, and the usual rootless prerequisites such as `newuidmap`, `newgidmap`, and `slirp4netns`. Copy `.env.example` to `.env` only when `.env` does not already exist; never overwrite configured provider keys.

Chrome and other supporting browsers can install the site as an app from the in-page Install button or browser menu. Installation requires HTTPS in production (localhost is accepted for development). The application shell is available offline, but forecast APIs always remain live and are never served from the offline cache.

The analyst desk supports previous/next-day navigation, team and league search, confidence filtering, responsive match cards, expected-goal and goal-market evidence, likely scorelines, immutable prediction traceability, and measured calibration. It never displays bookmaker odds or presents forecasts as guarantees.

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
docker compose run --rm backend backfill-results --previous-seasons 5
docker compose run --rm backend evaluate-models
docker compose run --rm backend generate-predictions
go test ./...
pytest
golangci-lint run
ruff check .
```

Create and immutably store a prediction for a known match:

```sh
curl -X POST localhost:8080/predict \
  -H 'Content-Type: application/json' \
  --data '{"match_id": 123}'
```

See [architecture](docs/architecture.md), [database](docs/database.md), [API](docs/api.md), [models](docs/models.md), and [deployment](docs/deployment.md) documentation.

## Disclaimer

Forecasts are estimates, not guaranteed outcomes. If you gamble, do so responsibly and only where legal. Never risk money you cannot afford to lose.
