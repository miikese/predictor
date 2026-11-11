# BetPredictor repository rules

BetPredictor is a football intelligence and calibrated forecasting platform. It is not a bookmaker or tipster service. Never add betting slips, stakes, accumulators, bookmaker promotions, links, or user-visible odds.

## Hard principles

- Predictions are probabilities, never guarantees, and always include confidence and data-quality status.
- Leagues are discovered from providers or CSV data and are never hardcoded.
- Never use information unavailable before kickoff.
- Predictions are immutable, timestamped, and tied to a model version.
- Never invent data. Missing values remain missing rather than becoming zero.
- Predicted and confirmed information must be clearly separated.
- Conclusions must be traceable to stored inputs.
- Provider and field failures must degrade gracefully.
- Secrets are environment variables only; keep `.env.example` current.
- Always show the informational and responsible-gambling disclaimer.

## Scope and quality

- Work on one approved phase at a time.
- Add tables and provider methods only in the phase that needs them.
- Go serves the API, scheduler, ingestion, and static frontend.
- Python/FastAPI contains the prediction engine.
- PostgreSQL changes use versioned SQL migrations.
- Frontend uses HTML, CSS, and vanilla JavaScript.
- Validate external data before storage and use transactions where needed.
- Keep dependencies minimal and pinned.
- Use Go tests, pytest, golangci-lint, and Ruff.

## Required workflow before each phase commit

```sh
docker compose up -d --build
go test ./...
golangci-lint run
pytest
ruff check .
curl localhost:8080/health
```

Commit only after all commands pass. Report built, tested, and unfinished functionality accurately.
