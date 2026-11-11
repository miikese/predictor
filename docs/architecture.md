# Phases 1–2 architecture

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
```

The Go binary provides serving/migration, sync/probe/window reporting, historical backfill, CSV import, and model-evaluation commands. Both live adapters implement the same core provider interface. Remote responses pass through timeouts, adaptive rate limits, bounded retries, caching, quota reservation, validation, and normalization before storage.

The scheduler takes a PostgreSQL advisory lock, allowing only one active synchronization process. Provider errors update health state and sync logs but do not remove stored data or stop the web service.

The Python service contains the Poisson, Dixon–Coles, Elo, fallback, and rolling-evaluation logic. Go retains ownership of PostgreSQL reads/writes: it selects history before the cutoff, calls Python, and stores immutable predictions and rating history.

## Keyless mode

Provider objects are constructed only when their environment key exists. With no keys, the scheduler becomes a safe no-op, the API and frontend remain healthy, and CSV-imported data remains fully available.
