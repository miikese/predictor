# Deployment guide

## Configuration

Copy `.env.example` to `.env`, replace PostgreSQL credentials, and optionally add provider keys. Never commit `.env`.

`PREDICTION_DAYS_AHEAD` controls the exact-time upcoming fixture window generated after each sync cycle. It defaults to 2 and must remain between 1 and 7. Scheduled generation is idempotent for each match/model version.

For production:

- Terminate TLS at a trusted reverse proxy.
- Restrict PostgreSQL so it is not publicly reachable.
- Store provider keys in the platform secret manager.
- Back up the PostgreSQL volume.
- Keep a single scheduler active; the advisory lock also protects accidental replicas.
- Review provider licensing, logo use and response-retention terms.

## Start and verify

```sh
docker compose up -d --build
curl localhost:8080/health
curl localhost:8080/ready
docker compose ps
```

The one-shot migration service must complete successfully before the backend starts. Provider outages are non-fatal: stored matches and CSV data continue to be served.
