# BetPredictor progress

## Current summary

- Done: Phase 2 remains complete and healthy. Phase 3 Step 1 audited every requested feature against the schema and stored rows in `docs/data-availability.md`; only recency/form, home/away splits, rest, congestion, head-to-head, and competition context are eligible. Interrupted Step 2 work was preserved in commit `532a915` on `phase3-wip`.
- Done: Phase 3 Step 2 retained Dixon–Coles after leakage-safe feature ablation. Phase 4 adds idempotent scheduled forecasts, daily analyst APIs, strongest-forecast ranking, live performance/calibration measurement, and the mobile analyst dashboard. Phase 5 turns that dashboard into an installable personal analyst desk with traceable expanded analysis, filtering, accessibility, responsive presentation, and browser hardening.
- Unavailable by design: `BETPREDICTOR_PROMPT.md` is absent, so the explicit approved Phase 3 task is the specification. xG/xGA, shots, injuries, suspensions, lineups, and odds are unavailable and will not be fabricated. No lawful odds source is configured, so no odds table or feature will be added.
- Leakage-safe evaluation on the same 2,500-match outer holdout (log loss / Brier): baseline 1.06733 / 0.64551; Poisson 1.02356 / 0.61348; Dixon–Coles 0.99602 / 0.59442; Elo 1.00297 / 0.59867. The earlier Phase 2 baseline was 1.06746 / 0.64559 before simultaneous-kickoff exclusion.
- Open decisions: Phase 5 is complete and validated. Live accuracy remains explicitly unavailable until scheduled forecasts reach full time and confirmed results arrive. Player analysis remains unavailable because no lawful player-observation dataset is stored; it will not be fabricated.

## Phase 5 — Professional personal analyst experience

- Reframed the frontend as an independent personal analyst desk with a clear identity, concise methodology, model accountability, and direct navigation between forecasts, performance, methodology, and data coverage.
- Added previous/today/next date controls, team/league search, confidence filtering, and a forecast-availability filter without changing or hiding the underlying stored data.
- Added accessible expandable match analysis showing expected goals, Over/Under 2.5, both-teams-to-score probability, the five most likely scorelines, evidence notes, comparative model strength, immutable prediction ID, model version, generation time, and input cutoff.
- Expanded analyst evidence with expected-goal and BTTS notes derived directly from stored model probabilities. No narrative uses unavailable lineups, injuries, player form, odds, or other invented inputs.
- Added live calibration-detail rendering when completed forecasts exist, while retaining a clear unavailable state before an honest sample accumulates.
- Added a skip link, keyboard focus treatment, semantic navigation, native expandable details, reduced-motion support, responsive filters, and verified desktop/mobile layouts.
- Added an installable Progressive Web App manifest, 192px/512px application icons, Chrome install prompt handling, and an offline application shell. The service worker bypasses forecast APIs and health endpoints so analytical data is never silently served stale.
- Chrome verification: a fresh headless Chrome profile loaded the real local site, exposed the in-page Install button through `beforeinstallprompt`, registered the service worker, and populated its shell cache. The manifest and service worker were served with the required security policy; the manifest uses `application/manifest+json`.
- Hardened the Go web boundary with a same-origin Content Security Policy, restricted browser permissions, framing denial, MIME-sniffing protection, no-referrer policy, and no-store API caching. Go regression tests verify the headers and installable frontend assets.
- Visual verification: headless Chromium rendered the populated 2026-11-19 analyst desk at 1440px and 390px widths; forecasts, controls, rankings, and analysis affordances were readable at both sizes. Temporary screenshots were deleted.
- Validation: `docker compose up -d --build`, `go test ./...`, `golangci-lint run`, `pytest` (19 passed with the 30-second timeout active), `ruff check .`, and `curl localhost:8080/health` all passed.

## Phase 4 — Daily football intelligence and accountability

- Added migration `000004_daily_forecasts`: predictions now record `manual` or `scheduled` generation source, and scheduled creation is idempotent per match/model version without weakening prediction immutability.
- Added a shared Go forecast service used by `POST /predict`, the scheduler, and the new `generate-predictions` command. Manual and scheduled forecasts use the same pre-kickoff input boundary and model-version storage path.
- Closed the historical-prediction loophole: predictions at or after kickoff and predictions for non-scheduled matches now return `prediction_closed` rather than storing information that could already include the result.
- After every sync cycle, the scheduler generates forecasts for exact-time fixtures in the configurable `PREDICTION_DAYS_AHEAD` window. Date-only fixtures are skipped because their exact pre-kickoff boundary is unknown.
- Added `GET /api/v1/forecasts`, `GET /api/v1/forecasts/strongest`, and `GET /api/v1/performance`. All displayed forecasts were stored before kickoff; performance excludes invalid/post-kickoff rows and uses accuracy, log loss, multiclass Brier score, and calibration bins.
- Strongest forecasts are ranked from confidence, data quality, leading probability, and outcome separation. No odds, bookmakers, stakes, value-bet language, or guarantees are present.
- Added probability-derived analyst commentary that remains traceable to the stored 1X2 and goal-market probabilities. Confirmed fixture/result fields and predicted information are visibly separated.
- Confidence now includes historical model reliability: High requires adequate samples, good data, and a model version proven to beat the chronological baseline on both log loss and Brier score.
- Rebuilt the mobile dashboard as a daily analyst desk with strongest forecasts, fixture-level probability bars, confidence/data-quality labels, model traceability, historical validation, live performance, coverage, and the responsible-gambling disclaimer.
- Real local verification: a seven-day generation run found 8 candidates and stored all 8 with zero failures; the immediate repeat found 0 candidates, proving idempotency. Forecast and strongest-ranking APIs returned the stored model 1.1.0 forecasts. Live performance correctly remains empty because none of those matches has finished yet.
- Cutoff verification: requesting a prediction for finished match 306 returned `409 prediction_closed`; the prediction count for that match remained zero, proving the rejected request did not write a row.
- Visual verification: headless Chromium rendered the populated 2026-11-19 analyst desk with five ranked forecasts and seven confirmed fixtures; the responsive layout and probability labelling were readable and correctly separated.
- Tests added for scheduled generation/idempotency, post-kickoff rejection, analyst summaries, ranking inputs, proper scoring rules, probability bounds, deterministic output, historical reliability, and prediction-window validation.
- Validation: `docker compose up -d --build`, `go test ./...`, `golangci-lint run`, `pytest` (19 passed with the 30-second timeout active), `ruff check .`, and `curl localhost:8080/health` all passed.

## Phase 3 Step 2 — Supported features, ablation, and ensemble

- Evaluated exactly 2,500 real matches in the same newest-20%-per-league outer holdout used by Phase 2. Expanding history now excludes all results at or after the target kickoff, including simultaneous matches.
- Used only audited pre-kickoff inputs: base-model probabilities, recency-weighted form, home/away splits, rest, congestion, prior head-to-head, and season competition context. xG, shots, availability, lineups, and odds were not added or approximated.
- Preserved missing observations as `None`. The dependency-free multinomial candidate uses explicit missingness indicators, so missing and numeric zero are distinct.
- Used an earlier per-league chronological validation window to select the ML feature set and learn non-negative ensemble weights. The final holdout was not used to fit those weights.
- Outer-holdout log loss / Brier by candidate: base-model ML 0.99748 / 0.59622; form 0.99848 / 0.59690; venue 1.00275 / 0.59976; schedule 0.99939 / 0.59752; head-to-head 0.99871 / 0.59716; competition 0.99804 / 0.59638; all supported 1.00316 / 0.59976.
- Pre-holdout validation selected the base-model-only ML candidate. It did not improve the outer holdout. The learned Poisson / Dixon–Coles / Elo / ML weights were 0.0 / 1.0 / 0.0 / 0.0, producing 0.99602 / 0.59442: exactly Dixon–Coles, not an improvement.
- The previous production 70% Dixon–Coles / 30% Elo publication scored 0.99647 / 0.59452, slightly worse than Dixon–Coles. Model version 1.1.0 therefore publishes Dixon–Coles directly while retaining Poisson and Elo component output for traceability.
- Decision: retain no Phase 3 feature set and no new ensemble. Only the already-supported Dixon–Coles component is promoted as the published 1X2 output; no unverified feature candidate was promoted.
- Performance safeguards: `pytest-timeout==2.3.1` enforces a 30-second per-test limit; evaluation tests use 70 synthetic matches; the real evaluation request has a bounded 15-minute client timeout. Direct 1X2 evaluation and incremental sufficient statistics avoid unused market work and repeated history scans.
- Validation: `docker compose up -d --build`, `go test ./...`, `golangci-lint run`, `pytest` (17 passed with the 30-second timeout active), `ruff check .`, and `curl localhost:8080/health` all passed. The final 2,500-match evaluation was persisted under `phase3-feature-evaluation` version 1.0.0.

## Phase 3 Step 2 recovery — test-hang guard and evaluator foundation

- Preserved all interrupted work first on branch `phase3-wip` as `wip: phase 3 step 2 (unverified)`; no uncommitted work was discarded.
- Diagnosed the apparent pytest hang independently of rolling evaluation: this environment's AnyIO worker-thread bridge deadlocked even for a trivial synchronous call. Unit tests now exercise route functions directly, while the required Docker health request continues to verify the real HTTP stack.
- Added pinned `pytest-timeout==2.3.1` with a 30-second signal timeout. The full Python suite uses a 70-match synthetic evaluation fixture and completes without calling the real rolling evaluation.
- Replaced quadratic repeated-history evaluation with exact decayed sufficient statistics for Poisson, Dixon–Coles, and Elo plus incremental supported-feature state. A regression test proves the incremental probabilities match the original formulas.
- Added individual ablations for form, venue splits, schedule/rest, head-to-head, competition context, and all supported features. Missing observations remain `None` and are represented by explicit missingness weights rather than zero.
- Added leakage tests proving target results and other results at the same kickoff cannot affect a prediction. Ensemble weights are learned only from the chronological validation window before the unchanged outer holdout and may assign zero weight to a component.
- Validation: `docker compose up -d --build`, `go test ./...`, `golangci-lint run`, `pytest` (16 passed), `ruff check .`, and `curl localhost:8080/health` all passed.

## Phase 3 Step 1 — Data-availability audit

- Confirmed 12,472 usable finished results across 13 provider-discovered competitions, spanning 2023-02-08 through 2026-11-08. All 12,482 stored fixtures currently have exact kickoff timestamps and populated round values.
- Available inputs are results, scores, timestamps, competition/season/round context, and home/away identities. These support recency-weighted form, venue splits, rest days, fixture congestion, prior head-to-head, and competition context without approximation.
- There are 3,632 distinct competition/team pairings in the historical results; 2,949 have at least two meetings. Head-to-head remains explicitly missing when no prior meeting exists.
- No observation tables or fields exist for xG/xGA, shots, injuries, player suspensions, lineups, or odds. Provider capability flags are metadata only. Odds were explicitly skipped because no lawful source is configured; no odds table was added.
- `BETPREDICTOR_PROMPT.md` was not found in the repository. The approved task's explicit Phase 3 feature list and data-honesty rules are being used as the specification.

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

## Task C — Phase 2 prediction engine

- Implemented pure-Python Poisson, Dixon–Coles, and Elo models. Dixon–Coles includes team attack/defence strength, explicit home advantage, league scoring level, 365-day half-life time decay, and a fitted low-score correction. Elo updates are chronological and 2,958 rating-history rows were persisted during the live prediction check.
- Added `POST /predict` to the Go API. Go loads the target and only finished league matches strictly before `min(now, kickoff)`, passes that history to FastAPI, registers immutable model metadata, stores the timestamped prediction/input cutoff, and persists Elo history. The live check for match 622 stored prediction 1 with high confidence and good data quality. An attempted update was rejected by the database immutability trigger.
- Output includes expected home/away goals, an 8×8 scoreline matrix, normalized 1X2 probabilities, Over/Under 1.5/2.5/3.5, BTTS, and five most likely scorelines. Leagues with 10–39 prior matches use a low-confidence Poisson fallback; fewer than 10 return `insufficient_data` without invented probabilities.
- Rolling evaluation used the most recent 20% per league as holdout and expanding pre-kickoff history for 2,500 real matches. Log loss / multiclass Brier: trivial baseline 1.06746 / 0.64559; Poisson 1.02357 / 0.61349; Dixon–Coles 0.99605 / 0.59444; Elo 1.00297 / 0.59867. All three models beat the league-average baseline on both metrics; Dixon–Coles performed best.
- Added tests for matrix normalization/non-negativity, 1X2 normalization, complementary binary markets, monotonic goal thresholds, positive expected goals, low-score correction scope, Elo chronology/finite ratings, sorted scorelines, thin/insufficient fallback, endpoint disclaimer/model version, and strict future-data rejection.
- Issues/decisions: `BETPREDICTOR_PROMPT.md` is absent and AGENTS.md contains no enumerated statistical validation rules, so implementation followed the complete Phase 2 requirements in the task and tested the mandatory probability/calibration/leakage invariants above. The first lint pass found only `datetime.UTC` style violations; they were corrected before the successful workflow. History is passed in each internal engine request rather than giving Python database credentials, keeping data selection and persistence in Go.
- Validation: `docker compose up -d --build`, `go test ./...`, `golangci-lint run`, `pytest` (9 passed), `ruff check .`, and `curl localhost:8080/health` all passed after the final model-version traceability fix.

## Task D — Documentation

- Added `docs/models.md` with plain-language maths, data-cutoff architecture, model/fallback behavior, exact holdout metrics, and limitations. Updated README, API, database, and architecture documentation for Phase 2, `/predict`, historical backfill/evaluation commands, season coverage, immutable predictions, and Elo history.
- Added the requested current summary at the top of this file, including completed work, the licence/specification issues, evaluation numbers, and decisions for the next approved run.
- Validation: `docker compose up -d --build`, `go test ./...`, `golangci-lint run`, `pytest` (9 passed), `ruff check .`, and `curl localhost:8080/health` all passed.
