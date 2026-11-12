# REST API

All API responses use `data`, optional `meta`, and optional `error` fields.

## `GET /health`

Process liveness. Returns HTTP 200 without requiring an active provider.

## `GET /ready`

Checks PostgreSQL connectivity.

## `GET /api/v1/matches?date=YYYY-MM-DD`

Returns stored matches for the configured application timezone. Scores are nullable and `kickoff_precision` is either `time` or `date`.

## `GET /api/v1/coverage`

Returns every discovered or imported league, per-provider capability flags, accessible/refused/unavailable season checks, stored match count, current season, and available date range.

## `GET /api/v1/status`

Returns whether a live provider is configured and the health/quota state of every provider. Keyless mode returns a successful response with the explicit message “No live provider configured. CSV-imported data remains available.”

## `GET /api/v1/forecasts?date=YYYY-MM-DD`

Returns the latest valid pre-kickoff forecast for each stored match on the requested local date. Each item separates confirmed match fields from predicted fields and includes:

- immutable prediction ID, generation source, generation time, and input cutoff;
- model name/version, confidence tier, and data-quality status;
- 1X2, expected goals, goal markets, BTTS, and likely scorelines when data is sufficient;
- a probability-derived analyst headline, goal outlook, expected-goal evidence, BTTS evidence, and ranking notes;
- the informational and responsible-gambling disclaimer.

Post-kickoff predictions are excluded.

Public API responses use `Cache-Control: no-store`. The service worker deliberately bypasses `/api/`, `/health`, and `/ready`, so installable-app support cannot replace live analytical data with a cached response.

## `GET /api/v1/forecasts/strongest?date=YYYY-MM-DD&limit=5`

Returns up to 20 daily forecasts ranked by confidence, data quality, leading probability, and separation from the next-most-likely outcome. The ranking is comparative model intelligence—not a guarantee, betting recommendation, or displayed odds product.

## `GET /api/v1/performance`

Returns live performance by model version using only the latest valid stored pre-kickoff forecast per match and version. Metrics include outcome accuracy, log loss, multiclass Brier score, and calibration bins. Current model metadata also exposes the separately labelled chronological historical holdout results.

## `POST /predict`

Creates and immutably stores a manual prediction for an existing future scheduled match. Requests at or after kickoff, and requests for non-scheduled matches, return `409 prediction_closed`.

```json
{
  "match_id": 622
}
```

The Go API selects only finished same-league matches before the input cutoff, calls the internal FastAPI engine, stores Elo rating history and the prediction, then returns:

- model name, version, parameters, and dataset fingerprint;
- input cutoff, generation timestamp, confidence, and data-quality status;
- expected home and away goals;
- scoreline probability matrix (0–0 through 7–7);
- 1X2 probabilities;
- Over/Under 1.5, 2.5, and 3.5 probabilities;
- BTTS probabilities;
- five most likely scorelines;
- individual Poisson, Dixon–Coles, and Elo outputs when data is sufficient;
- the informational/responsible-gambling disclaimer.

Thin-data responses use `status=fallback` with low confidence. Fewer than ten prior league matches return `status=insufficient_data` and no invented probabilities.

Errors include `400 invalid_request`, `404 match_not_found`, `409 prediction_closed`, `502 prediction_failed`, and `503 engine_unavailable`.

## Internal engine metadata

`GET /model` on the internal FastAPI service returns the current model name, version, algorithm, parameters, and historical validation metadata. It is used for idempotent scheduled generation and is not a public bookmaker or odds endpoint.
