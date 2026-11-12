from __future__ import annotations

import math
from collections import defaultdict
from collections.abc import Mapping
from dataclasses import dataclass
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
    state = FeatureState()
    for match in sorted(history, key=lambda item: (item.kickoff_at, item.match_id)):
        if match.kickoff_at < input_cutoff:
            state.update(match)
    return state.features(target, input_cutoff, base_probabilities)


@dataclass
class WeightedTotals:
    weight: float = 0.0
    points: float = 0.0
    goal_difference: float = 0.0
    as_of: datetime | None = None

    def decay_to(self, cutoff: datetime) -> None:
        if self.as_of is None:
            self.as_of = cutoff
            return
        if cutoff < self.as_of:
            raise ValueError("feature state cannot move backwards")
        elapsed_days = (cutoff - self.as_of).total_seconds() / 86400.0
        factor = math.exp(-math.log(2.0) * elapsed_days / FORM_HALF_LIFE_DAYS)
        self.weight *= factor
        self.points *= factor
        self.goal_difference *= factor
        self.as_of = cutoff

    def add(self, cutoff: datetime, points: float, goal_difference: float) -> None:
        self.decay_to(cutoff)
        self.weight += 1.0
        self.points += points
        self.goal_difference += goal_difference

    def averages(self, cutoff: datetime) -> tuple[float | None, float | None]:
        self.decay_to(cutoff)
        if self.weight <= 0:
            return None, None
        return self.points / self.weight, self.goal_difference / self.weight


class FeatureState:
    """Incremental pre-kickoff feature state for chronological evaluation."""

    def __init__(self) -> None:
        self.form: defaultdict[int, WeightedTotals] = defaultdict(WeightedTotals)
        self.home_venue: defaultdict[int, WeightedTotals] = defaultdict(WeightedTotals)
        self.away_venue: defaultdict[int, WeightedTotals] = defaultdict(WeightedTotals)
        self.head_to_head: defaultdict[tuple[int, int], WeightedTotals] = defaultdict(
            WeightedTotals
        )
        self.appearances: defaultdict[int, list[tuple[datetime, str]]] = defaultdict(list)
        self.seasons: defaultdict[str, dict[str, int]] = defaultdict(
            lambda: {"matches": 0, "home_wins": 0, "draws": 0, "goals": 0}
        )

    def features(
        self,
        target: TargetMatch,
        input_cutoff: datetime,
        base_probabilities: Mapping[str, Mapping[str, float]],
    ) -> dict[str, float | None]:
        features: dict[str, float | None] = {
            "poisson_home": base_probabilities["poisson"]["home"],
            "poisson_draw": base_probabilities["poisson"]["draw"],
            "dixon_coles_home": base_probabilities["dixon_coles"]["home"],
            "dixon_coles_draw": base_probabilities["dixon_coles"]["draw"],
            "elo_home": base_probabilities["elo"]["home"],
            "elo_draw": base_probabilities["elo"]["draw"],
        }

        home_form = self.form[target.home_team_id].averages(input_cutoff)
        away_form = self.form[target.away_team_id].averages(input_cutoff)
        features["form_points_difference"] = _difference(home_form[0], away_form[0], 3.0)
        features["form_goal_difference"] = _difference(home_form[1], away_form[1], 3.0)

        home_venue = self.home_venue[target.home_team_id].averages(input_cutoff)
        away_venue = self.away_venue[target.away_team_id].averages(input_cutoff)
        features["venue_points_difference"] = _difference(
            home_venue[0], away_venue[0], 3.0
        )
        features["venue_goal_difference"] = _difference(
            home_venue[1], away_venue[1], 3.0
        )

        features["rest_days_difference"] = self._rest_difference(target, input_cutoff)
        features["congestion_difference"] = self._congestion_difference(target, input_cutoff)

        meetings = self.head_to_head[
            (target.home_team_id, target.away_team_id)
        ].averages(input_cutoff)
        features["head_to_head_points"] = _scale(meetings[0], 3.0)
        features["head_to_head_goal_difference"] = _scale(meetings[1], 3.0)

        season = self.seasons.get(target.season) if target.season is not None else None
        if season is not None and season["matches"]:
            features["season_home_win_rate"] = season["home_wins"] / season["matches"]
            features["season_draw_rate"] = season["draws"] / season["matches"]
            features["season_goals_per_match"] = _clamp(
                (season["goals"] / season["matches"]) / 5.0, 0.0, 1.0
            )
        else:
            features["season_home_win_rate"] = None
            features["season_draw_rate"] = None
            features["season_goals_per_match"] = None
        return features

    def update(self, match: MatchRecord) -> None:
        home_result = _team_result(match, match.home_team_id)
        away_result = _team_result(match, match.away_team_id)
        if home_result is None or away_result is None:
            raise ValueError("match teams must have a result")
        home_points, home_goal_difference = home_result
        away_points, away_goal_difference = away_result
        self.form[match.home_team_id].add(
            match.kickoff_at, home_points, home_goal_difference
        )
        self.form[match.away_team_id].add(
            match.kickoff_at, away_points, away_goal_difference
        )
        self.home_venue[match.home_team_id].add(
            match.kickoff_at, home_points, home_goal_difference
        )
        self.away_venue[match.away_team_id].add(
            match.kickoff_at, away_points, away_goal_difference
        )
        self.head_to_head[(match.home_team_id, match.away_team_id)].add(
            match.kickoff_at, home_points, home_goal_difference
        )
        self.head_to_head[(match.away_team_id, match.home_team_id)].add(
            match.kickoff_at, away_points, away_goal_difference
        )
        self.appearances[match.home_team_id].append(
            (match.kickoff_at, match.kickoff_precision)
        )
        self.appearances[match.away_team_id].append(
            (match.kickoff_at, match.kickoff_precision)
        )
        if match.season is not None:
            season = self.seasons[match.season]
            season["matches"] += 1
            season["goals"] += match.home_score + match.away_score
            if match.home_score > match.away_score:
                season["home_wins"] += 1
            elif match.home_score == match.away_score:
                season["draws"] += 1

    def _rest_difference(
        self, target: TargetMatch, input_cutoff: datetime
    ) -> float | None:
        if target.kickoff_precision != "time" or input_cutoff > target.kickoff_at:
            return None
        home = self.appearances.get(target.home_team_id, [])
        away = self.appearances.get(target.away_team_id, [])
        if not home or not away or home[-1][1] != "time" or away[-1][1] != "time":
            return None
        home_days = (target.kickoff_at - home[-1][0]).total_seconds() / 86400.0
        away_days = (target.kickoff_at - away[-1][0]).total_seconds() / 86400.0
        return _clamp((home_days - away_days) / 14.0, -1.0, 1.0)

    def _congestion_difference(
        self, target: TargetMatch, input_cutoff: datetime
    ) -> float | None:
        counts = []
        window_start = target.kickoff_at.timestamp() - CONGESTION_WINDOW_DAYS * 86400.0
        for team_id in (target.home_team_id, target.away_team_id):
            appearances = self.appearances.get(team_id, [])
            if not appearances:
                return None
            relevant = [
                (kickoff, precision)
                for kickoff, precision in appearances
                if window_start <= kickoff.timestamp() < input_cutoff.timestamp()
            ]
            if any(precision != "time" for _, precision in relevant):
                return None
            counts.append(len(relevant))
        return _clamp((counts[0] - counts[1]) / 5.0, -1.0, 1.0)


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


def _difference(first: float | None, second: float | None, scale: float) -> float | None:
    if first is None or second is None:
        return None
    return _clamp((first - second) / scale, -1.0, 1.0)


def _scale(value: float | None, scale: float) -> float | None:
    if value is None:
        return None
    return _clamp(value / scale, -1.0, 1.0)


def _clamp(value: float, minimum: float, maximum: float) -> float:
    return max(minimum, min(maximum, value))
