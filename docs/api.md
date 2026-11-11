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

## `POST /predict`

Creates and immutably stores a Phase 2 prediction for an existing match.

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

Errors include `400 invalid_request`, `404 match_not_found`, `502 prediction_failed`, and `503 engine_unavailable`.
