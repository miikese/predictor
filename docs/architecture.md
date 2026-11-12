# Phases 1–5 architecture

```mermaid
flowchart LR
    FD[football-data.org] --> P[Provider adapters]
    AF[API-Football optional] --> P
    CSV[Licensed CSV files] --> P
    P --> N[Validation and normalization]
    N --> DB[(PostgreSQL)]
    S[Quota-aware scheduler] --> P
    DB --> API[Go REST API]
    API --> UI[Static dashboard]
    API -->|pre-kickoff history| PY[FastAPI prediction engine]
    PY -->|probabilities + Elo history| API
    API --> R[Daily forecast ranking and performance]
    R --> UI
```

The Go binary provides serving/migration, sync/probe/window reporting, historical backfill, CSV import, model evaluation, and idempotent scheduled forecast generation. Both live adapters implement the same core provider interface. Remote responses pass through timeouts, adaptive rate limits, bounded retries, caching, quota reservation, validation, and normalization before storage.

The scheduler takes a PostgreSQL advisory lock, allowing only one active synchronization process. After each sync cycle it asks the forecast service to create one scheduled prediction per exact-time upcoming match and model version. Provider or engine errors are logged per cycle and do not remove stored data or stop the web service.

The Python service contains the Poisson, Dixon–Coles, Elo, fallback, and rolling-evaluation logic. Go retains ownership of PostgreSQL reads/writes: it selects history before the cutoff, calls Python, and stores immutable predictions and rating history.

The analyst API reads only predictions whose generation timestamp and input cutoff are before kickoff. It derives daily views, strongest-forecast rankings, live log loss, multiclass Brier score, outcome accuracy, and calibration bins from stored probabilities and confirmed results. Post-kickoff predictions are rejected and excluded from performance reporting.

The installable personal analyst desk uses the same daily forecast response for summary and expanded analysis. Expected goals, goal thresholds, both-teams-to-score probability, likely scorelines, confidence, data quality, model version, immutable prediction ID, generation timestamp, and input cutoff remain attached to the displayed conclusion. Client-side search and filters operate only on already returned matches and never alter stored predictions.

A same-origin service worker caches the application shell for installed/offline presentation but explicitly bypasses every API and health route. The Go HTTP boundary adds same-origin content security, framing denial, MIME-sniffing protection, a no-referrer policy, restricted browser permissions, and no-store caching for API responses.

## Keyless mode

Provider objects are constructed only when their environment key exists. With no keys, the scheduler becomes a safe no-op, the API and frontend remain healthy, and CSV-imported data remains fully available.
