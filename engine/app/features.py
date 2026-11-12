from __future__ import annotations

import math
from collections.abc import Mapping
from datetime import datetime

from app.schemas import MatchRecord, TargetMatch

FORM_FEATURES = (
    "form_points_difference",
    "form_goal_difference",
)
VENUE_FEATURES = (
    "venue_points_difference",
    "venue_goal_difference",
)
SCHEDULE_FEATURES = (
    "rest_days_difference",
    "congestion_difference",
)
HEAD_TO_HEAD_FEATURES = (
    "head_to_head_points",
    "head_to_head_goal_difference",
)
COMPETITION_FEATURES = (
    "season_home_win_rate",
    "season_draw_rate",
    "season_goals_per_match",
)
BASE_MODEL_FEATURES = (
    "poisson_home",
    "poisson_draw",
    "dixon_coles_home",
    "dixon_coles_draw",
    "elo_home",
    "elo_draw",
)
ALL_PHASE3_FEATURES = (
    *BASE_MODEL_FEATURES,
    *FORM_FEATURES,
    *VENUE_FEATURES,
    *SCHEDULE_FEATURES,
    *HEAD_TO_HEAD_FEATURES,
    *COMPETITION_FEATURES,
)

FORM_HALF_LIFE_DAYS = 90.0
CONGESTION_WINDOW_DAYS = 14.0


def phase3_features(
    history: list[MatchRecord],
    target: TargetMatch,
    input_cutoff: datetime,
    base_probabilities: Mapping[str, Mapping[str, float]],
) -> dict[str, float | None]:
    """Build supported features while preserving unavailable values as None."""
    features: dict[str, float | None] = {
        "poisson_home": base_probabilities["poisson"]["home"],
        "poisson_draw": base_probabilities["poisson"]["draw"],
        "dixon_coles_home": base_probabilities["dixon_coles"]["home"],
        "dixon_coles_draw": base_probabilities["dixon_coles"]["draw"],
        "elo_home": base_probabilities["elo"]["home"],
        "elo_draw": base_probabilities["elo"]["draw"],
    }

    team_form = {
        target.home_team_id: _weighted_team_totals(),
        target.away_team_id: _weighted_team_totals(),
    }
    home_venue = _weighted_team_totals()
    away_venue = _weighted_team_totals()
    last_played: dict[int, datetime | None] = {
        target.home_team_id: None,
        target.away_team_id: None,
    }
    prior_appearance = {target.home_team_id: False, target.away_team_id: False}
    congestion = {target.home_team_id: 0, target.away_team_id: 0}
    head_to_head = _weighted_team_totals()
    season_home_wins = season_draws = season_matches = season_goals = 0

    for match in history:
        if match.kickoff_at >= input_cutoff:
            continue
        weight = _decay_weight(match.kickoff_at, input_cutoff)
        for team_id in (target.home_team_id, target.away_team_id):
            team_result = _team_result(match, team_id)
            if team_result is None:
                continue
            points, goal_difference = team_result
            totals = team_form[team_id]
            _add_weighted(totals, weight, points, goal_difference)
            prior_appearance[team_id] = True
            if last_played[team_id] is None or match.kickoff_at > last_played[team_id]:
                last_played[team_id] = match.kickoff_at
            age_days = (input_cutoff - match.kickoff_at).total_seconds() / 86400.0
            if age_days <= CONGESTION_WINDOW_DAYS:
                congestion[team_id] += 1

        if match.home_team_id == target.home_team_id:
            home_result = _team_result(match, target.home_team_id)
            if home_result is None:
                raise ValueError("home venue result is unavailable")
            points, goal_difference = home_result
            _add_weighted(home_venue, weight, points, goal_difference)
        if match.away_team_id == target.away_team_id:
            away_result = _team_result(match, target.away_team_id)
            if away_result is None:
                raise ValueError("away venue result is unavailable")
            points, goal_difference = away_result
            _add_weighted(away_venue, weight, points, goal_difference)

        if {match.home_team_id, match.away_team_id} == {
            target.home_team_id,
            target.away_team_id,
        }:
            meeting_result = _team_result(match, target.home_team_id)
            if meeting_result is None:
                raise ValueError("head-to-head result is unavailable")
            points, goal_difference = meeting_result
            _add_weighted(head_to_head, weight, points, goal_difference)

        if target.season is not None and match.season == target.season:
            season_matches += 1
            season_goals += match.home_score + match.away_score
            if match.home_score > match.away_score:
                season_home_wins += 1
            elif match.home_score == match.away_score:
                season_draws += 1

    home_form = _averages(team_form[target.home_team_id])
    away_form = _averages(team_form[target.away_team_id])
    features["form_points_difference"] = _difference(home_form[0], away_form[0], 3.0)
    features["form_goal_difference"] = _difference(home_form[1], away_form[1], 3.0)

    home_venue_average = _averages(home_venue)
    away_venue_average = _averages(away_venue)
    features["venue_points_difference"] = _difference(
        home_venue_average[0], away_venue_average[0], 3.0
    )
    features["venue_goal_difference"] = _difference(
        home_venue_average[1], away_venue_average[1], 3.0
    )

    features["rest_days_difference"] = _rest_difference(last_played, target, input_cutoff)
    if all(prior_appearance.values()):
        features["congestion_difference"] = _clamp(
            (congestion[target.home_team_id] - congestion[target.away_team_id]) / 5.0,
            -1.0,
            1.0,
        )
    else:
        features["congestion_difference"] = None

    head_to_head_average = _averages(head_to_head)
    features["head_to_head_points"] = _scale(head_to_head_average[0], 3.0)
    features["head_to_head_goal_difference"] = _scale(head_to_head_average[1], 3.0)

    if season_matches:
        features["season_home_win_rate"] = season_home_wins / season_matches
        features["season_draw_rate"] = season_draws / season_matches
        features["season_goals_per_match"] = _clamp(
            (season_goals / season_matches) / 5.0, 0.0, 1.0
        )
    else:
        features["season_home_win_rate"] = None
        features["season_draw_rate"] = None
        features["season_goals_per_match"] = None
    return features


def _weighted_team_totals() -> dict[str, float]:
    return {"weight": 0.0, "points": 0.0, "goal_difference": 0.0}


def _add_weighted(
    totals: dict[str, float], weight: float, points: float, goal_difference: float
) -> None:
    totals["weight"] += weight
    totals["points"] += weight * points
    totals["goal_difference"] += weight * goal_difference


def _averages(totals: Mapping[str, float]) -> tuple[float | None, float | None]:
    if totals["weight"] <= 0:
        return None, None
    return (
        totals["points"] / totals["weight"],
        totals["goal_difference"] / totals["weight"],
    )


def _team_result(match: MatchRecord, team_id: int) -> tuple[float, float] | None:
    if match.home_team_id == team_id:
        goals_for, goals_against = match.home_score, match.away_score
    elif match.away_team_id == team_id:
        goals_for, goals_against = match.away_score, match.home_score
    else:
        return None
    points = 3.0 if goals_for > goals_against else 0.0
    if goals_for == goals_against:
        points = 1.0
    return points, float(goals_for - goals_against)


def _decay_weight(kickoff: datetime, cutoff: datetime) -> float:
    age_days = max(0.0, (cutoff - kickoff).total_seconds() / 86400.0)
    return math.exp(-math.log(2.0) * age_days / FORM_HALF_LIFE_DAYS)


def _difference(first: float | None, second: float | None, scale: float) -> float | None:
    if first is None or second is None:
        return None
    return _clamp((first - second) / scale, -1.0, 1.0)


def _scale(value: float | None, scale: float) -> float | None:
    if value is None:
        return None
    return _clamp(value / scale, -1.0, 1.0)


def _rest_difference(
    last_played: Mapping[int, datetime | None],
    target: TargetMatch,
    input_cutoff: datetime,
) -> float | None:
    if target.kickoff_precision != "time":
        return None
    home_last = last_played[target.home_team_id]
    away_last = last_played[target.away_team_id]
    if home_last is None or away_last is None:
        return None
    if input_cutoff > target.kickoff_at:
        return None
    home_days = (target.kickoff_at - home_last).total_seconds() / 86400.0
    away_days = (target.kickoff_at - away_last).total_seconds() / 86400.0
    return _clamp((home_days - away_days) / 14.0, -1.0, 1.0)


def _clamp(value: float, minimum: float, maximum: float) -> float:
    return max(minimum, min(maximum, value))
