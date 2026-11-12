from __future__ import annotations

import hashlib
import json
import math
from collections import defaultdict
from dataclasses import dataclass
from datetime import UTC, datetime
from typing import Any

from app.schemas import MatchRecord, PredictionRequest, TargetMatch

MODEL_NAME = "betpredictor-football-models"
MODEL_VERSION = "1.1.0"
MODEL_ALGORITHM = "dixon-coles-primary+poisson+elo-traceability"
MODEL_VALIDATION = {
    "evaluated_matches": 2500,
    "log_loss": 0.9960239580397465,
    "brier_score": 0.5944194894318202,
    "baseline_log_loss": 1.0673333359781079,
    "baseline_brier_score": 0.6455051948115801,
}
MAX_GOALS = 7
MIN_FULL_MODEL_MATCHES = 40
MIN_FALLBACK_MATCHES = 10
TIME_DECAY_HALF_LIFE_DAYS = 365.0
ELO_INITIAL = 1500.0
ELO_HOME_ADVANTAGE = 65.0
ELO_K = 20.0


@dataclass(frozen=True)
class ExpectedGoals:
    home: float
    away: float


def decay_weight(kickoff: datetime, cutoff: datetime) -> float:
    age_days = max(0.0, (cutoff - kickoff).total_seconds() / 86400.0)
    return math.exp(-math.log(2.0) * age_days / TIME_DECAY_HALF_LIFE_DAYS)


def poisson_probability(goals: int, expected: float) -> float:
    return math.exp(-expected) * expected**goals / math.factorial(goals)


def score_matrix(expected: ExpectedGoals, rho: float = 0.0) -> list[list[float]]:
    matrix: list[list[float]] = []
    for home_goals in range(MAX_GOALS + 1):
        row = []
        for away_goals in range(MAX_GOALS + 1):
            probability = poisson_probability(home_goals, expected.home)
            probability *= poisson_probability(away_goals, expected.away)
            probability *= low_score_factor(
                home_goals,
                away_goals,
                expected.home,
                expected.away,
                rho,
            )
            row.append(max(0.0, probability))
        matrix.append(row)
    total = sum(sum(row) for row in matrix)
    if total <= 0:
        raise ValueError("scoreline matrix has no probability mass")
    return [[value / total for value in row] for row in matrix]


def score_outcome_probabilities(
    expected: ExpectedGoals, rho: float = 0.0
) -> dict[str, float]:
    """Calculate normalized 1X2 probabilities without materializing market output."""
    home_probabilities = [
        poisson_probability(goals, expected.home) for goals in range(MAX_GOALS + 1)
    ]
    away_probabilities = [
        poisson_probability(goals, expected.away) for goals in range(MAX_GOALS + 1)
    ]
    outcomes = {"home": 0.0, "draw": 0.0, "away": 0.0}
    total = 0.0
    for home_goals, home_probability in enumerate(home_probabilities):
        for away_goals, away_probability in enumerate(away_probabilities):
            probability = home_probability * away_probability
            probability *= low_score_factor(
                home_goals, away_goals, expected.home, expected.away, rho
            )
            probability = max(0.0, probability)
            total += probability
            if home_goals > away_goals:
                outcomes["home"] += probability
            elif home_goals == away_goals:
                outcomes["draw"] += probability
            else:
                outcomes["away"] += probability
    if total <= 0:
        raise ValueError("scoreline matrix has no probability mass")
    return {name: probability / total for name, probability in outcomes.items()}


def low_score_factor(
    home_goals: int,
    away_goals: int,
    home_expected: float,
    away_expected: float,
    rho: float,
) -> float:
    if home_goals == 0 and away_goals == 0:
        return 1.0 - home_expected * away_expected * rho
    if home_goals == 0 and away_goals == 1:
        return 1.0 + home_expected * rho
    if home_goals == 1 and away_goals == 0:
        return 1.0 + away_expected * rho
    if home_goals == 1 and away_goals == 1:
        return 1.0 - rho
    return 1.0


def weighted_league_rates(history: list[MatchRecord], cutoff: datetime) -> ExpectedGoals:
    total_weight = 0.0
    home_goals = 0.0
    away_goals = 0.0
    for match in history:
        weight = decay_weight(match.kickoff_at, cutoff)
        total_weight += weight
        home_goals += weight * match.home_score
        away_goals += weight * match.away_score
    if total_weight <= 0:
        raise ValueError("league rates require historical matches")
    return ExpectedGoals(
        home=max(0.05, home_goals / total_weight),
        away=max(0.05, away_goals / total_weight),
    )


def poisson_expected_goals(
    history: list[MatchRecord], target: TargetMatch, cutoff: datetime
) -> ExpectedGoals:
    league = weighted_league_rates(history, cutoff)
    smoothing = 6.0
    home_scored = home_games = away_conceded = away_games = 0.0
    away_scored = away_team_games = home_conceded = home_team_games = 0.0
    for match in history:
        weight = decay_weight(match.kickoff_at, cutoff)
        if match.home_team_id == target.home_team_id:
            home_scored += weight * match.home_score
            home_conceded += weight * match.away_score
            home_games += weight
            home_team_games += weight
        if match.away_team_id == target.away_team_id:
            away_scored += weight * match.away_score
            away_conceded += weight * match.home_score
            away_team_games += weight
            away_games += weight
    home_attack = (home_scored + smoothing * league.home) / (home_games + smoothing)
    away_defence = (away_conceded + smoothing * league.home) / (away_games + smoothing)
    away_attack = (away_scored + smoothing * league.away) / (away_team_games + smoothing)
    home_defence = (home_conceded + smoothing * league.away) / (home_team_games + smoothing)
    return ExpectedGoals(
        home=clamp(math.sqrt(home_attack * away_defence), 0.05, 5.0),
        away=clamp(math.sqrt(away_attack * home_defence), 0.05, 5.0),
    )


def dixon_coles_expected_goals(
    history: list[MatchRecord], target: TargetMatch, cutoff: datetime
) -> ExpectedGoals:
    league = weighted_league_rates(history, cutoff)
    league_rate = math.sqrt(league.home * league.away)
    home_advantage = math.sqrt(league.home / league.away)
    smoothing = 8.0
    scored: dict[int, float] = defaultdict(float)
    conceded: dict[int, float] = defaultdict(float)
    games: dict[int, float] = defaultdict(float)
    for match in history:
        weight = decay_weight(match.kickoff_at, cutoff)
        scored[match.home_team_id] += weight * match.home_score
        scored[match.away_team_id] += weight * match.away_score
        conceded[match.home_team_id] += weight * match.away_score
        conceded[match.away_team_id] += weight * match.home_score
        games[match.home_team_id] += weight
        games[match.away_team_id] += weight

    def attack(team_id: int) -> float:
        rate = (scored[team_id] + smoothing * league_rate) / (games[team_id] + smoothing)
        return rate / league_rate

    def defence(team_id: int) -> float:
        rate = (conceded[team_id] + smoothing * league_rate) / (games[team_id] + smoothing)
        return rate / league_rate

    return ExpectedGoals(
        home=clamp(
            league_rate
            * home_advantage
            * attack(target.home_team_id)
            * defence(target.away_team_id),
            0.05,
            5.0,
        ),
        away=clamp(
            league_rate
            / home_advantage
            * attack(target.away_team_id)
            * defence(target.home_team_id),
            0.05,
            5.0,
        ),
    )


def estimate_rho(history: list[MatchRecord], cutoff: datetime) -> float:
    if len(history) < MIN_FULL_MODEL_MATCHES:
        return 0.0
    league = weighted_league_rates(history, cutoff)
    best_rho = 0.0
    best_loss = math.inf
    for step in range(-10, 11):
        rho = step / 100.0
        loss = 0.0
        valid = True
        for match in history:
            if match.home_score > 1 or match.away_score > 1:
                continue
            factor = low_score_factor(
                match.home_score,
                match.away_score,
                league.home,
                league.away,
                rho,
            )
            if factor <= 0:
                valid = False
                break
            loss -= decay_weight(match.kickoff_at, cutoff) * math.log(factor)
        if valid and loss < best_loss:
            best_loss = loss
            best_rho = rho
    return best_rho


def matrix_markets(matrix: list[list[float]]) -> dict[str, Any]:
    home = draw = away = btts = 0.0
    over = {"1.5": 0.0, "2.5": 0.0, "3.5": 0.0}
    scorelines = []
    for home_goals, row in enumerate(matrix):
        for away_goals, probability in enumerate(row):
            if home_goals > away_goals:
                home += probability
            elif home_goals == away_goals:
                draw += probability
            else:
                away += probability
            total_goals = home_goals + away_goals
            for threshold in (1.5, 2.5, 3.5):
                if total_goals > threshold:
                    over[str(threshold)] += probability
            if home_goals > 0 and away_goals > 0:
                btts += probability
            scorelines.append(
                {
                    "home_goals": home_goals,
                    "away_goals": away_goals,
                    "probability": probability,
                }
            )
    scorelines.sort(key=lambda item: item["probability"], reverse=True)
    return {
        "1x2": {"home": home, "draw": draw, "away": away},
        "over_under": {
            threshold: {"over": probability, "under": 1.0 - probability}
            for threshold, probability in over.items()
        },
        "btts": {"yes": btts, "no": 1.0 - btts},
        "most_likely_scorelines": scorelines[:5],
    }


def elo_model(
    history: list[MatchRecord], target: TargetMatch, include_history: bool = True
) -> dict[str, Any]:
    ratings: dict[int, float] = defaultdict(lambda: ELO_INITIAL)
    rating_history = []
    for match in sorted(history, key=lambda item: (item.kickoff_at, item.match_id)):
        home_before = ratings[match.home_team_id]
        away_before = ratings[match.away_team_id]
        expected_home = elo_expected(home_before + ELO_HOME_ADVANTAGE, away_before)
        actual_home = 1.0 if match.home_score > match.away_score else 0.0
        if match.home_score == match.away_score:
            actual_home = 0.5
        change = ELO_K * (actual_home - expected_home)
        home_after = home_before + change
        away_after = away_before - change
        ratings[match.home_team_id] = home_after
        ratings[match.away_team_id] = away_after
        if include_history:
            rating_history.extend(
                [
                    elo_history_row(match, match.home_team_id, home_before, home_after),
                    elo_history_row(match, match.away_team_id, away_before, away_after),
                ]
            )
    home_rating = ratings[target.home_team_id]
    away_rating = ratings[target.away_team_id]
    home_no_draw = elo_expected(home_rating + ELO_HOME_ADVANTAGE, away_rating)
    rating_gap = abs((home_rating + ELO_HOME_ADVANTAGE) - away_rating)
    draw = clamp(0.29 * math.exp(-rating_gap / 500.0), 0.12, 0.3)
    probabilities = {
        "home": (1.0 - draw) * home_no_draw,
        "draw": draw,
        "away": (1.0 - draw) * (1.0 - home_no_draw),
    }
    return {
        "home_rating": home_rating,
        "away_rating": away_rating,
        "1x2": probabilities,
        "history": rating_history,
    }


def elo_expected(home_rating: float, away_rating: float) -> float:
    return 1.0 / (1.0 + 10.0 ** ((away_rating - home_rating) / 400.0))


def elo_history_row(
    match: MatchRecord, team_id: int, rating_before: float, rating_after: float
) -> dict[str, Any]:
    return {
        "league_id": match.league_id,
        "team_id": team_id,
        "match_id": match.match_id,
        "rating_before": rating_before,
        "rating_after": rating_after,
        "as_of": match.kickoff_at,
    }


def predict(request: PredictionRequest) -> dict[str, Any]:
    history = sorted(request.history, key=lambda item: (item.kickoff_at, item.match_id))
    data_fingerprint = fingerprint(history)
    base = {
        "model": {
            "name": MODEL_NAME,
            "version": MODEL_VERSION,
            "algorithm": MODEL_ALGORITHM,
            "parameters": model_parameters(),
            "dataset_fingerprint": data_fingerprint,
        },
        "input_cutoff": request.input_cutoff,
        "history_match_count": len(history),
        "disclaimer": (
            "Informational probability estimate only; outcomes are not guaranteed. "
            "If you gamble, do so responsibly and only where legal."
        ),
    }
    if len(history) < MIN_FALLBACK_MATCHES:
        return {
            **base,
            "confidence": "low",
            "data_quality": "insufficient",
            "status": "insufficient_data",
            "reason": f"fewer than {MIN_FALLBACK_MATCHES} prior league matches",
            "prediction": None,
            "elo_history": [],
        }

    poisson_expected = poisson_expected_goals(history, request.target, request.input_cutoff)
    poisson = matrix_markets(score_matrix(poisson_expected))
    if len(history) < MIN_FULL_MODEL_MATCHES:
        return {
            **base,
            "confidence": "low",
            "data_quality": "limited",
            "status": "fallback",
            "reason": f"fewer than {MIN_FULL_MODEL_MATCHES} prior league matches",
            "prediction": {
                "expected_goals": expected_dict(poisson_expected),
                "scoreline_matrix": score_matrix(poisson_expected),
                **poisson,
                "models": {"poisson": poisson},
            },
            "elo_history": [],
        }

    dc_expected = dixon_coles_expected_goals(history, request.target, request.input_cutoff)
    rho = estimate_rho(history, request.input_cutoff)
    dc_matrix = score_matrix(dc_expected, rho)
    dc = matrix_markets(dc_matrix)
    elo = elo_model(history, request.target)
    team_samples = team_sample_counts(history, request.target)
    historically_validated = (
        MODEL_VALIDATION["log_loss"] < MODEL_VALIDATION["baseline_log_loss"]
        and MODEL_VALIDATION["brier_score"] < MODEL_VALIDATION["baseline_brier_score"]
    )
    confidence = (
        "high"
        if historically_validated and len(history) >= 300 and min(team_samples) >= 20
        else "medium"
    )
    return {
        **base,
        "confidence": confidence,
        "data_quality": "good",
        "status": "predicted",
        "prediction": {
            "expected_goals": expected_dict(dc_expected),
            "scoreline_matrix": dc_matrix,
            "1x2": dc["1x2"],
            "over_under": dc["over_under"],
            "btts": dc["btts"],
            "most_likely_scorelines": dc["most_likely_scorelines"],
            "models": {
                "poisson": {"expected_goals": expected_dict(poisson_expected), **poisson},
                "dixon_coles": {
                    "expected_goals": expected_dict(dc_expected),
                    "rho": rho,
                    **dc,
                },
                "elo": {key: value for key, value in elo.items() if key != "history"},
            },
        },
        "elo_history": elo["history"],
    }


def team_sample_counts(history: list[MatchRecord], target: TargetMatch) -> tuple[int, int]:
    home = sum(
        match.home_team_id == target.home_team_id or match.away_team_id == target.home_team_id
        for match in history
    )
    away = sum(
        match.home_team_id == target.away_team_id or match.away_team_id == target.away_team_id
        for match in history
    )
    return home, away


def expected_dict(expected: ExpectedGoals) -> dict[str, float]:
    return {"home": expected.home, "away": expected.away}


def model_parameters() -> dict[str, Any]:
    return {
        "max_goals": MAX_GOALS,
        "minimum_full_model_matches": MIN_FULL_MODEL_MATCHES,
        "minimum_fallback_matches": MIN_FALLBACK_MATCHES,
        "time_decay_half_life_days": TIME_DECAY_HALF_LIFE_DAYS,
        "elo_initial": ELO_INITIAL,
        "elo_home_advantage": ELO_HOME_ADVANTAGE,
        "elo_k": ELO_K,
        "published_full_model_1x2": "dixon_coles",
        "historical_validation": MODEL_VALIDATION,
    }


def current_model() -> dict[str, Any]:
    return {
        "name": MODEL_NAME,
        "version": MODEL_VERSION,
        "algorithm": MODEL_ALGORITHM,
        "parameters": model_parameters(),
    }


def fingerprint(history: list[MatchRecord]) -> str:
    identity = [
        [
            match.match_id,
            match.kickoff_at.astimezone(UTC).isoformat(),
            match.home_score,
            match.away_score,
        ]
        for match in history
    ]
    encoded = json.dumps(identity, separators=(",", ":")).encode()
    return hashlib.sha256(encoded).hexdigest()


def clamp(value: float, minimum: float, maximum: float) -> float:
    return max(minimum, min(maximum, value))
