# Phase 3 data availability

This audit records what Phase 3 may use without inventing or approximating data. It
reflects the local database on 2026-11-12: 12,472 finished matches with complete
scores across 13 discovered competitions, from 2023-02-08 through 2026-11-08.

Missing observations remain missing. Provider capability flags are not observations
and are not treated as match data.

| Requested feature | Status | Stored evidence and decision |
|---|---|---|
| Recency-weighted form | Available | Finished results contain kickoff timestamps and home/away scores. Form may be calculated only from matches strictly before the target kickoff. |
| Home/away splits | Available | Every result identifies the home team, away team, and score. Venue-specific rates may be calculated from prior results. |
| Rest days | Available for the current dataset | All 12,482 stored fixtures currently have exact kickoff timestamps. Rest is the elapsed time since a team's latest earlier match. If a prior match is absent, rest remains missing. |
| Fixture congestion | Available | Dated team appearances support counts in explicit pre-kickoff windows. Only earlier matches may be counted. |
| Head-to-head | Available but sometimes sparse | Team identities, competition, dates, and scores support prior meetings. The database has 3,632 competition/team pairings; 2,949 have at least two meetings. If no earlier meeting exists, the feature remains missing. |
| Competition context | Available | Matches carry a discovered `league_id`, season, round, and competition type. Models may learn only from the target competition's earlier results; competitions are never hardcoded. |
| xG/xGA | Unavailable | No expected-goals observations or table exist. Goals are not relabelled or used as an xG approximation. |
| Shots | Unavailable | No shot observations or fixture-statistics table exists. |
| Injuries | Unavailable | No injury observations or injury table exists. |
| Suspensions | Unavailable | No suspension observations or player-availability table exists. A match status of `suspended` describes a fixture, not a player suspension. |
| Lineups | Unavailable | No lineup observations or lineup table exists. |
| Odds | Skipped | No lawful odds source is configured and no odds observations or table exist. Phase 3 will not add an odds table or odds feature. |

The API-Football adapter can preserve provider-level capability flags returned while
discovering leagues, but the configured stored history is from football-data.org and
contains only fixtures/results/teams. Capability metadata must never be converted
into a claimed observation.

## Phase 3 modelling boundary

Candidate additions are limited to recency-weighted form, home/away splits, rest and
congestion, prior head-to-head, and competition context. Each candidate feature set
must be evaluated chronologically on the same Phase 2 holdout. A feature set is used
in production only if it improves holdout log loss; Brier score is also reported.

An ML candidate is permitted because 12,472 usable labelled matches are present, but
it must use only the available pre-kickoff features above. Ensemble weights must be
learned on chronological out-of-sample predictions from data before the final
holdout. No missing value may be replaced with zero.

Phase 3 Step 2 evaluated every eligible feature set on the unchanged outer holdout.
None improved Dixon–Coles log loss, and the learned ensemble assigned 100% weight to
Dixon–Coles. The feature candidates remain documented and testable but are not used
in production.

Forecasts are informational probability estimates, not guarantees. If you gamble,
do so responsibly and only where legal. Never risk money you cannot afford to lose.
