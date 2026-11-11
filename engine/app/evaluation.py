import math
from collections import defaultdict
from typing import Any

from app.models import (
    MODEL_NAME,
    MODEL_VERSION,
    dixon_coles_expected_goals,
    elo_model,
    estimate_rho,
    fingerprint,
    matrix_markets,
    model_parameters,
    poisson_expected_goals,
    score_matrix,
)
from app.schemas import EvaluationRequest, MatchRecord, TargetMatch


def evaluate(request: EvaluationRequest) -> dict[str, Any]:
    by_league: dict[int, list[MatchRecord]] = defaultdict(list)
    for match in request.matches:
        by_league[match.league_id].append(match)

    predictions: dict[str, list[tuple[dict[str, float], str]]] = defaultdict(list)
    league_reports = []
    for league_id, matches in sorted(by_league.items()):
        matches.sort(key=lambda item: (item.kickoff_at, item.match_id))
        if len(matches) < 50:
            continue
        holdout = max(20, int(len(matches) * request.holdout_fraction))
        split = len(matches) - holdout
        initial = matches[:split]
        baseline = outcome_rates(initial)
        evaluated = 0
        for index in range(split, len(matches)):
            actual_match = matches[index]
            history = matches[:index]
            target = target_from_match(actual_match)
            poisson = matrix_markets(
                score_matrix(poisson_expected_goals(history, target, actual_match.kickoff_at))
            )["1x2"]
            dc_expected = dixon_coles_expected_goals(history, target, actual_match.kickoff_at)
            dc = matrix_markets(
                score_matrix(dc_expected, estimate_rho(history, actual_match.kickoff_at))
            )["1x2"]
            elo = elo_model(history, target)["1x2"]
            actual = outcome(actual_match)
            predictions["trivial_baseline"].append((baseline, actual))
            predictions["poisson"].append((poisson, actual))
            predictions["dixon_coles"].append((dc, actual))
            predictions["elo"].append((elo, actual))
            evaluated += 1
        league_reports.append(
            {"league_id": league_id, "training_matches": split, "test_matches": evaluated}
        )

    return {
        "model": {
            "name": MODEL_NAME,
            "version": MODEL_VERSION,
            "algorithm": "poisson+dixon-coles+elo",
            "parameters": model_parameters(),
            "dataset_fingerprint": fingerprint(
                sorted(request.matches, key=lambda item: item.match_id)
            ),
        },
        "holdout_strategy": "most recent 20% per league, expanding pre-kickoff history",
        "evaluated_matches": len(predictions["trivial_baseline"]),
        "metrics": {name: metrics(rows) for name, rows in predictions.items()},
        "leagues": league_reports,
    }


def target_from_match(match: MatchRecord) -> TargetMatch:
    return TargetMatch(
        match_id=match.match_id,
        league_id=match.league_id,
        kickoff_at=match.kickoff_at,
        home_team_id=match.home_team_id,
        away_team_id=match.away_team_id,
        home_team=match.home_team,
        away_team=match.away_team,
    )


def outcome(match: MatchRecord) -> str:
    if match.home_score > match.away_score:
        return "home"
    if match.home_score < match.away_score:
        return "away"
    return "draw"


def outcome_rates(matches: list[MatchRecord]) -> dict[str, float]:
    counts = {"home": 1.0, "draw": 1.0, "away": 1.0}
    for match in matches:
        counts[outcome(match)] += 1.0
    total = sum(counts.values())
    return {key: value / total for key, value in counts.items()}


def metrics(rows: list[tuple[dict[str, float], str]]) -> dict[str, float]:
    if not rows:
        return {"log_loss": math.nan, "brier_score": math.nan}
    log_loss = 0.0
    brier = 0.0
    for probabilities, actual in rows:
        log_loss -= math.log(max(1e-15, probabilities[actual]))
        for outcome_name in ("home", "draw", "away"):
            observed = 1.0 if outcome_name == actual else 0.0
            brier += (probabilities[outcome_name] - observed) ** 2
    return {"log_loss": log_loss / len(rows), "brier_score": brier / len(rows)}
