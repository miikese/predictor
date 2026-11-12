# Prediction models

BetPredictor produces informational probability estimates, not guarantees. If you gamble, do so responsibly and only where legal. Never risk money you cannot afford to lose.

## Data boundary

The Go API selects match history and passes it to the Python engine in each internal request. Python has no database credentials. For a future match, the input cutoff is the request time; for a historical match, it is the kickoff time. Only finished matches with kickoff timestamps strictly before that cutoff are included.

Each stored prediction records its model version, generation timestamp, input cutoff, dataset fingerprint, confidence, and data-quality status. Database triggers reject prediction updates and deletes.

Model version 1.1.0 also exposes its leakage-safe 2,500-match validation metrics as model metadata. High confidence requires both adequate league/team samples and a historically validated model that beats the trivial baseline on log loss and Brier score. Probability size alone never determines confidence.

## Poisson baseline

The baseline treats each team's goals as an independent Poisson count. Expected home and away goals are estimated from time-weighted home attack and opposing defence rates, with six-match smoothing toward the league's home and away scoring averages.

For expected goals `λ`, the probability of scoring `k` goals is:

```text
P(goals = k) = exp(-λ) × λ^k / k!
```

The engine calculates scores from 0–0 through 7–7 and normalizes the truncated matrix to total probability 1.

## Dixon–Coles

Dixon–Coles starts with a league-specific goal rate. Home advantage is the square root of the league's home-to-away scoring ratio. Each team has smoothed attack and defence strengths relative to the league rate:

```text
home expected goals = league rate × home advantage × home attack × away defence
away expected goals = league rate ÷ home advantage × away attack × home defence
```

Older matches receive exponentially less weight, with a 365-day half-life. A fitted `rho` parameter adjusts the four low-score cells (0–0, 0–1, 1–0, and 1–1), where independent Poisson assumptions are least realistic. The corrected matrix is constrained to non-negative values and normalized.

## Elo

Every team starts at 1500. Before a match, 65 rating points are added to the home side. Expected strength uses the standard logistic Elo curve, and ratings move with `K = 20` after each chronological result. Draw probability decreases gently as the rating gap grows; the remaining probability is split between home and away using the Elo expectation.

Each before/after rating is stored in `elo_rating_history` against the model version, team, and source match.

## Combined output and fallbacks

For leagues with at least 40 prior matches, model version 1.1.0 publishes the Dixon–Coles 1X2 estimate. Goal totals, BTTS, expected goals, and scorelines also use the Dixon–Coles matrix. Poisson and Elo results remain exposed for traceability. The earlier fixed 70% Dixon–Coles / 30% Elo publication was retired after it scored slightly worse on the leakage-safe holdout.

- 40 or more prior league matches: full model, medium or high confidence depending on total and team-specific samples.
- 10–39 prior matches: low-confidence Poisson fallback using observed league/team rates.
- Fewer than 10 prior matches: `insufficient_data`; no probabilities are invented.

## Phase 2 evaluation

Evaluation used 12,472 real finished provider matches. Within each league, the newest 20% was held out. Predictions were produced chronologically with expanding history, so no held-out or post-kickoff result was available to an earlier prediction. A trivial baseline used the training split's league-average home/draw/away rates.

| Model | Log loss | Multiclass Brier score |
|---|---:|---:|
| Trivial league baseline | 1.06746 | 0.64559 |
| Poisson | 1.02357 | 0.61349 |
| Dixon–Coles | 0.99605 | 0.59444 |
| Elo | 1.00297 | 0.59867 |

Lower is better for both metrics. All three models improved on the trivial baseline over 2,500 held-out matches; Dixon–Coles performed best in this evaluation.

## Phase 3 Step 2 evaluation

Phase 3 kept the same newest-20%-per-league outer holdout membership. Predictions use only results with kickoff times strictly earlier than the target, including when multiple matches share a kickoff. Feature selection and ensemble weights were learned on the preceding chronological validation window, not on the outer holdout.

The leakage-safe rerun produced the following outer-holdout scores. The small difference from the Phase 2 baseline (previously 1.06746 / 0.64559) comes from excluding results at the same kickoff from training inputs.

| Candidate | Log loss | Multiclass Brier score | Decision |
|---|---:|---:|---|
| Trivial league baseline | 1.06733 | 0.64551 | Reference only |
| Poisson | 1.02356 | 0.61348 | Worse than Dixon–Coles |
| Dixon–Coles | 0.99602 | 0.59442 | Retained production model |
| Elo | 1.00297 | 0.59867 | Worse than Dixon–Coles |
| Previous fixed 70% Dixon–Coles / 30% Elo | 0.99647 | 0.59452 | Retired; worse than Dixon–Coles |
| ML base-model probabilities | 0.99748 | 0.59622 | Not retained |
| ML + recency-weighted form | 0.99848 | 0.59690 | Not retained |
| ML + home/away venue splits | 1.00275 | 0.59976 | Not retained |
| ML + rest/congestion | 0.99939 | 0.59752 | Not retained |
| ML + head-to-head | 0.99871 | 0.59716 | Not retained |
| ML + competition context | 0.99804 | 0.59638 | Not retained |
| ML + all supported features | 1.00316 | 0.59976 | Not retained |
| Learned ensemble | 0.99602 | 0.59442 | No improvement; not retained |

Pre-holdout validation selected the base-model-only ML candidate, but it did not beat Dixon–Coles on the outer holdout. The learned ensemble assigned weights `0.0 / 1.0 / 0.0 / 0.0` to Poisson / Dixon–Coles / Elo / ML, so it was exactly Dixon–Coles rather than an improvement. No Phase 3 feature set or new ensemble is included in production; version 1.1.0 publishes the retained Dixon–Coles component directly.

## Known limitations

- Results cover competitions and seasons allowed by the configured football-data.org key; refused and unavailable seasons remain explicitly recorded as such.
- The official football-data.co.uk free-file notice currently prohibits automated/AI training use, so those CSVs were not used.
- Team-name reconciliation uses provider short names and conservative date/team matching. Ambiguous candidates are not merged automatically.
- The models do not yet use lineups, injuries, player availability, weather, travel, or tactical changes.
- A fixed time-decay rate and global Elo parameters may not be optimal for every league.
- The score matrix truncates at seven goals per team and renormalizes the remaining mass.
- Evaluation measures historical calibration and discrimination; it does not guarantee future performance.
