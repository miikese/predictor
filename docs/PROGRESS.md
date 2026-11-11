# BetPredictor progress

## Task A — Real-data pipeline and empty-fixture diagnosis

- Added a rate-limited `provider-window-report` command that queries football-data.org in inclusive ten-date chunks through the existing adapter. It can persist the past window without bypassing validation or transactions.
- Fixed two ingestion defects: football-data.org treats `dateTo` as exclusive, so single-day requests had been empty and chunk-end dates were omitted; provider-identity reconciliation could also collide when a competition's canonical fields differed between endpoints. Regression tests cover both cases.
- Previous 21 days (2026-10-21 through 2026-11-10): 315 matches stored, 315 saved, 9 created on the corrected chunk-end dates, 306 safely updated, 0 rejected.
- Next 21 days (2026-11-11 through 2026-12-01): 211 provider matches. Per-competition past/future counts: Bundesliga 27/18, Campeonato Brasileiro Série A 30/31, Championship 48/36, Copa Libertadores 2/2, Eredivisie 27/18, European Championship 0/0, FIFA World Cup 0/0, Ligue 1 27/18, Premier League 30/21, Primeira Liga 26/9, Primera Division 31/20, Serie A 40/20, UEFA Champions League 27/18.
- Evidence: the provider returned 2 UTC fixtures on 2026-11-14 and 4 on 2026-11-18. After the fix, normal sync created all 6; the Casablanca API exposes them across local dates 2026-11-14/15 and 2026-11-18/19. A past date (2026-11-08) returns 34 finished matches, and the dashboard loads the same `/api/v1/matches` endpoint.
- Decision: the schedule is sparse around the international window, but the earlier all-zero result was not genuine; it was primarily the exclusive-end date bug.
- Validation: `docker compose up -d --build`, `go test ./...`, `golangci-lint run`, `pytest` (1 passed), `ruff check .`, and `curl localhost:8080/health` all passed. The first live storage attempt exposed the provider-identity collision; the corrected retry passed.

## Task B — Historical training data

- Added `backfill-results`, a rate-limited provider command, plus versioned `league_season_coverage` storage exposed by `/api/v1/coverage`. The audit records accessible, refused, and unavailable seasons without converting missing access into zero-match data.
- football-data.org supplied 12,472 finished matches. Recurring leagues allowed seasons 2026, 2025, 2024, and 2023, then refused 2022 with HTTP 403. European Championship supplied 2024, with 2023/2022 unavailable and 2021 refused. FIFA World Cup supplied 2026, with 2025/2024/2023 unavailable and 2022 refused. No result rows were rejected.
- The official football-data.co.uk data page was checked before downloading. Its current notice says the free files are for private individuals only and are “NOT commercial or data training products using automated bots/scrapers/AI.” No files were downloaded or imported because using them for this prediction-engine training run would violate that stated restriction. `data/` is nevertheless gitignored for future lawfully licensed local datasets.
- Added cross-provider match reconciliation using league, season, a 24-hour date window, and normalized full/short team names. A real provider match mirrored through the CSV importer initially exposed a duplicate (35 instead of 34 matches); after the fix and cleanup, the retry reported `created=0, updated=1` and the API count remained 34. The one duplicate test row and its two orphan teams were removed transactionally; recovery would require a database backup, but their provider reference was merged into the retained real match first.
- Decision: Task C will train only on the lawfully accessed provider history. The prohibited football-data.co.uk CSV subtask remains unfinished rather than being worked around through scraping or unlicensed automation.
- Validation: `docker compose up -d --build`, `go test ./...`, `golangci-lint run`, `pytest` (1 passed), `ruff check .`, and `curl localhost:8080/health` all passed.
