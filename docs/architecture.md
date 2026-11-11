# Phase 1 architecture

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
    PY[FastAPI engine health service]
```

The Go binary provides `serve`, `migrate`, `sync`, `provider-probe`, and `import-csv` commands. Both live adapters implement the same four-method provider interface. Remote responses pass through timeouts, rate limits, bounded retries, caching, quota reservation, validation, and normalization before storage.

The scheduler takes a PostgreSQL advisory lock, allowing only one active synchronization process. Provider errors update health state and sync logs but do not remove stored data or stop the web service.

The Python service intentionally contains health/readiness endpoints only. Statistical models are Phase 2 work.

## Keyless mode

Provider objects are constructed only when their environment key exists. With no keys, the scheduler becomes a safe no-op, the API and frontend remain healthy, and CSV-imported data remains fully available.
