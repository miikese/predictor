import itertools
import math
from collections import defaultdict
from collections.abc import Iterator
from dataclasses import dataclass
from datetime import datetime
from typing import Any

from app.features import (
    BASE_MODEL_FEATURES,
    COMPETITION_FEATURES,
    FORM_FEATURES,
    HEAD_TO_HEAD_FEATURES,
    SCHEDULE_FEATURES,
    VENUE_FEATURES,
    FeatureState,
)
from app.ml import DEFAULT_EPOCHS, SoftmaxModel, TrainingExample
from app.models import (
    ELO_HOME_ADVANTAGE,
    ELO_INITIAL,
    ELO_K,
    MIN_FULL_MODEL_MATCHES,
    TIME_DECAY_HALF_LIFE_DAYS,
    ExpectedGoals,
    clamp,
    elo_expected,
    fingerprint,
    low_score_factor,
    model_parameters,
    score_outcome_probabilities,
)
from app.schemas import EvaluationRequest, MatchRecord, TargetMatch

MIN_ML_FIT_EXAMPLES = 100
ENSEMBLE_GRID_STEP = 0.1
EVALUATION_MODEL_NAME = "phase3-feature-evaluation"
EVALUATION_MODEL_VERSION = "1.0.0"
FEATURE_SETS = {
    "ml_base_models": BASE_MODEL_FEATURES,
    "ml_form": (*BASE_MODEL_FEATURES, *FORM_FEATURES),
    "ml_venue": (*BASE_MODEL_FEATURES, *VENUE_FEATURES),
    "ml_schedule": (*BASE_MODEL_FEATURES, *SCHEDULE_FEATURES),
    "ml_head_to_head": (*BASE_MODEL_FEATURES, *HEAD_TO_HEAD_FEATURES),
    "ml_competition": (*BASE_MODEL_FEATURES, *COMPETITION_FEATURES),
    "ml_all_supported": (
        *BASE_MODEL_FEATURES,
        *FORM_FEATURES,
        *VENUE_FEATURES,
        *SCHEDULE_FEATURES,
        *HEAD_TO_HEAD_FEATURES,
        *COMPETITION_FEATURES,
    ),
}


@dataclass(frozen=True)
class EvaluationExample:
    index: int
    kickoff_at: datetime
    features: dict[str, float | None]
    components: dict[str, dict[str, float]]
    actual: str


@dataclass
class DecayedVector:
    values: dict[str, float]
    as_of: datetime | None = None

    def decay_to(self, cutoff: datetime) -> None:
        if self.as_of is None:
            self.as_of = cutoff
            return
        if cutoff < self.as_of:
            raise ValueError("model state cannot move backwards")
        elapsed_days = (cutoff - self.as_of).total_seconds() / 86400.0
        factor = math.exp(-math.log(2.0) * elapsed_days / TIME_DECAY_HALF_LIFE_DAYS)
        for name in self.values:
            self.values[name] *= factor
        self.as_of = cutoff

    def add(self, cutoff: datetime, **increments: float) -> None:
        self.decay_to(cutoff)
        for name, value in increments.items():
            self.values[name] += value


def team_vector() -> DecayedVector:
    return DecayedVector({"games": 0.0, "scored": 0.0, "conceded": 0.0})


class RollingModelState:
    """Exact sufficient statistics for expanding pre-kickoff model evaluation."""

    def __init__(self) -> None:
        self.league = DecayedVector(
            {
                "weight": 0.0,
                "home_goals": 0.0,
                "away_goals": 0.0,
                "low_00": 0.0,
                "low_01": 0.0,
                "low_10": 0.0,
                "low_11": 0.0,
            }
        )
        self.home_role: defaultdict[int, DecayedVector] = defaultdict(team_vector)
        self.away_role: defaultdict[int, DecayedVector] = defaultdict(team_vector)
        self.teams: defaultdict[int, DecayedVector] = defaultdict(team_vector)
        self.ratings: defaultdict[int, float] = defaultdict(lambda: ELO_INITIAL)
        self.match_count = 0

    def components(
        self, target: TargetMatch, cutoff: datetime
    ) -> dict[str, dict[str, float]]:
        self.league.decay_to(cutoff)
        league = self.league.values
        if league["weight"] <= 0:
            raise ValueError("model components require prior matches")
        league_home = max(0.05, league["home_goals"] / league["weight"])
        league_away = max(0.05, league["away_goals"] / league["weight"])

        home_role = self.home_role[target.home_team_id]
        away_role = self.away_role[target.away_team_id]
        home_role.decay_to(cutoff)
        away_role.decay_to(cutoff)
        smoothing = 6.0
        home_attack = (
            home_role.values["scored"] + smoothing * league_home
        ) / (home_role.values["games"] + smoothing)
        home_defence = (
            home_role.values["conceded"] + smoothing * league_away
        ) / (home_role.values["games"] + smoothing)
        away_attack = (
            away_role.values["scored"] + smoothing * league_away
        ) / (away_role.values["games"] + smoothing)
        away_defence = (
            away_role.values["conceded"] + smoothing * league_home
        ) / (away_role.values["games"] + smoothing)
        poisson_expected = ExpectedGoals(
            home=clamp(math.sqrt(home_attack * away_defence), 0.05, 5.0),
            away=clamp(math.sqrt(away_attack * home_defence), 0.05, 5.0),
        )

        home_team = self.teams[target.home_team_id]
        away_team = self.teams[target.away_team_id]
        home_team.decay_to(cutoff)
        away_team.decay_to(cutoff)
        league_rate = math.sqrt(league_home * league_away)
        home_advantage = math.sqrt(league_home / league_away)
        dc_smoothing = 8.0

        def attack(values: dict[str, float]) -> float:
            rate = (values["scored"] + dc_smoothing * league_rate) / (
                values["games"] + dc_smoothing
            )
            return rate / league_rate

        def defence(values: dict[str, float]) -> float:
            rate = (values["conceded"] + dc_smoothing * league_rate) / (
                values["games"] + dc_smoothing
            )
            return rate / league_rate

        dc_expected = ExpectedGoals(
            home=clamp(
                league_rate
                * home_advantage
                * attack(home_team.values)
                * defence(away_team.values),
                0.05,
                5.0,
            ),
            away=clamp(
                league_rate
                / home_advantage
                * attack(away_team.values)
                * defence(home_team.values),
                0.05,
                5.0,
            ),
        )
        rho = self._rho(league_home, league_away)

        home_rating = self.ratings[target.home_team_id]
        away_rating = self.ratings[target.away_team_id]
        home_no_draw = elo_expected(home_rating + ELO_HOME_ADVANTAGE, away_rating)
        rating_gap = abs((home_rating + ELO_HOME_ADVANTAGE) - away_rating)
        draw = clamp(0.29 * math.exp(-rating_gap / 500.0), 0.12, 0.3)
        elo = {
            "home": (1.0 - draw) * home_no_draw,
            "draw": draw,
            "away": (1.0 - draw) * (1.0 - home_no_draw),
        }
        return {
            "poisson": score_outcome_probabilities(poisson_expected),
            "dixon_coles": score_outcome_probabilities(dc_expected, rho),
            "elo": elo,
        }

    def update(self, match: MatchRecord) -> None:
        low_score = {"low_00": 0.0, "low_01": 0.0, "low_10": 0.0, "low_11": 0.0}
        key = f"low_{match.home_score}{match.away_score}"
        if key in low_score:
            low_score[key] = 1.0
        self.league.add(
            match.kickoff_at,
            weight=1.0,
            home_goals=float(match.home_score),
            away_goals=float(match.away_score),
            **low_score,
        )
        self.home_role[match.home_team_id].add(
            match.kickoff_at,
            games=1.0,
            scored=float(match.home_score),
            conceded=float(match.away_score),
        )
        self.away_role[match.away_team_id].add(
            match.kickoff_at,
            games=1.0,
            scored=float(match.away_score),
            conceded=float(match.home_score),
        )
        self.teams[match.home_team_id].add(
            match.kickoff_at,
            games=1.0,
            scored=float(match.home_score),
            conceded=float(match.away_score),
        )
        self.teams[match.away_team_id].add(
            match.kickoff_at,
            games=1.0,
            scored=float(match.away_score),
            conceded=float(match.home_score),
        )

        home_before = self.ratings[match.home_team_id]
        away_before = self.ratings[match.away_team_id]
        expected_home = elo_expected(home_before + ELO_HOME_ADVANTAGE, away_before)
        actual_home = 1.0 if match.home_score > match.away_score else 0.0
        if match.home_score == match.away_score:
            actual_home = 0.5
        change = ELO_K * (actual_home - expected_home)
        self.ratings[match.home_team_id] = home_before + change
        self.ratings[match.away_team_id] = away_before - change
        self.match_count += 1

    def _rho(self, league_home: float, league_away: float) -> float:
        if self.match_count < MIN_FULL_MODEL_MATCHES:
            return 0.0
        best_rho = 0.0
        best_loss = math.inf
        score_keys = {(0, 0): "low_00", (0, 1): "low_01", (1, 0): "low_10", (1, 1): "low_11"}
        for step in range(-10, 11):
            rho = step / 100.0
            loss = 0.0
            valid = True
            for (home_score, away_score), key in score_keys.items():
                factor = low_score_factor(
                    home_score, away_score, league_home, league_away, rho
                )
                if factor <= 0:
                    valid = False
                    break
                loss -= self.league.values[key] * math.log(factor)
            if valid and loss < best_loss:
                best_loss = loss
                best_rho = rho
        return best_rho


def evaluate(request: EvaluationRequest) -> dict[str, Any]:
    by_league: dict[int, list[MatchRecord]] = defaultdict(list)
    for match in request.matches:
        by_league[match.league_id].append(match)

    predictions: dict[str, list[tuple[dict[str, float], str]]] = defaultdict(list)
    validation_components: dict[
        str, list[tuple[dict[str, dict[str, float]], str]]
    ] = defaultdict(list)
    outer_components: dict[str, list[tuple[dict[str, dict[str, float]], str]]] = defaultdict(
        list
    )
    league_reports = []
    for league_id, matches in sorted(by_league.items()):
        matches.sort(key=lambda item: (item.kickoff_at, item.match_id))
        if len(matches) < 50:
            continue
        holdout = max(20, int(len(matches) * request.holdout_fraction))
        split = len(matches) - holdout
        outer_cutoff = matches[split].kickoff_at
        initial = [match for match in matches[:split] if match.kickoff_at < outer_cutoff]
        baseline = outcome_rates(initial)
        validation_count = max(20, int(split * request.holdout_fraction))
        validation_start = max(MIN_FULL_MODEL_MATCHES, split - validation_count)
        validation_start = min(validation_start, split)
        validation_cutoff = (
            matches[validation_start].kickoff_at if validation_start < split else outer_cutoff
        )
        examples = build_examples(matches, start_index=min(MIN_FULL_MODEL_MATCHES, split))
        validation_fit_examples = [
            example
            for example in examples
            if example.index < validation_start and example.kickoff_at < validation_cutoff
        ]
        outer_fit_examples = [
            example
            for example in examples
            if example.index < split and example.kickoff_at < outer_cutoff
        ]
        validation_examples = [
            example for example in examples if validation_start <= example.index < split
        ]
        outer_examples = [example for example in examples if example.index >= split]

        validation_ml_supported = len(validation_fit_examples) >= MIN_ML_FIT_EXAMPLES
        outer_ml_supported = len(outer_fit_examples) >= MIN_ML_FIT_EXAMPLES
        for feature_set_name, feature_names in FEATURE_SETS.items():
            validation_model = (
                fit_model(validation_fit_examples, feature_names)
                if validation_ml_supported
                else None
            )
            outer_model = (
                fit_model(outer_fit_examples, feature_names)
                if outer_ml_supported
                else None
            )
            for example in validation_examples:
                ml_probability = ml_or_fallback(validation_model, example)
                components = {**example.components, "ml": ml_probability}
                validation_components[feature_set_name].append((components, example.actual))
            for example in outer_examples:
                ml_probability = ml_or_fallback(outer_model, example)
                predictions[feature_set_name].append((ml_probability, example.actual))
                components = {**example.components, "ml": ml_probability}
                outer_components[feature_set_name].append((components, example.actual))

        for example in outer_examples:
            predictions["trivial_baseline"].append((baseline, example.actual))
            for component_name, probability in example.components.items():
                predictions[component_name].append((probability, example.actual))
            phase2_ensemble = blend_components(
                example.components, {"dixon_coles": 0.7, "elo": 0.3}
            )
            predictions["phase2_fixed_ensemble"].append(
                (phase2_ensemble, example.actual)
            )

        league_reports.append(
            {
                "league_id": league_id,
                "training_matches": split,
                "internal_validation_matches": len(validation_examples),
                "test_matches": len(outer_examples),
                "validation_ml_fit_examples": len(validation_fit_examples),
                "outer_ml_fit_examples": len(outer_fit_examples),
                "validation_ml_supported": validation_ml_supported,
                "outer_ml_supported": outer_ml_supported,
            }
        )

    if not predictions["trivial_baseline"]:
        raise ValueError("evaluation requires at least one league with 50 finished matches")
    validation_metrics = {
        name: metrics([(components["ml"], actual) for components, actual in rows])
        for name, rows in validation_components.items()
    }
    selected_ml = min(FEATURE_SETS, key=lambda name: validation_metrics[name]["log_loss"])
    ensemble_components = ("poisson", "dixon_coles", "elo", "ml")
    weights = learn_ensemble_weights(
        validation_components[selected_ml], ensemble_components, ENSEMBLE_GRID_STEP
    )
    predictions["learned_ensemble"] = [
        (blend_components(components, weights), actual)
        for components, actual in outer_components[selected_ml]
    ]
    all_metrics = {name: metrics(rows) for name, rows in predictions.items()}

    return {
        "model": {
            "name": EVALUATION_MODEL_NAME,
            "version": EVALUATION_MODEL_VERSION,
            "algorithm": "poisson+dixon-coles+elo+phase3-candidate-evaluation",
            "parameters": {
                **model_parameters(),
                "minimum_ml_fit_examples": MIN_ML_FIT_EXAMPLES,
                "ml_training_epochs": DEFAULT_EPOCHS,
                "ensemble_grid_step": ENSEMBLE_GRID_STEP,
                "feature_sets": {name: list(values) for name, values in FEATURE_SETS.items()},
            },
            "dataset_fingerprint": fingerprint(
                sorted(request.matches, key=lambda item: item.match_id)
            ),
        },
        "holdout_strategy": (
            "most recent 20% per league, expanding pre-kickoff history; "
            "ensemble weights learned on the preceding chronological validation window"
        ),
        "evaluated_matches": len(predictions["trivial_baseline"]),
        "metrics": all_metrics,
        "validation_metrics": validation_metrics,
        "selection": {
            "ml_feature_set": selected_ml,
            "feature_set_improves_holdout": {
                name: score["log_loss"] < all_metrics["dixon_coles"]["log_loss"]
                for name, score in all_metrics.items()
                if name in FEATURE_SETS
            },
            "selected_ml_improves_holdout": (
                all_metrics[selected_ml]["log_loss"] < all_metrics["dixon_coles"]["log_loss"]
            ),
            "ensemble_weights": weights,
            "ensemble_improves_holdout": (
                all_metrics["learned_ensemble"]["log_loss"]
                < all_metrics["dixon_coles"]["log_loss"]
            ),
        },
        "leagues": league_reports,
    }


def build_examples(
    matches: list[MatchRecord], start_index: int = MIN_FULL_MODEL_MATCHES
) -> list[EvaluationExample]:
    ordered = sorted(matches, key=lambda item: (item.kickoff_at, item.match_id))
    examples = []
    model_state = RollingModelState()
    feature_state = FeatureState()
    indexed = list(enumerate(ordered))
    for _, group in itertools.groupby(indexed, key=lambda row: row[1].kickoff_at):
        same_kickoff = list(group)
        for index, actual_match in same_kickoff:
            if index < start_index or model_state.match_count == 0:
                continue
            target = target_from_match(actual_match)
            components = model_state.components(target, actual_match.kickoff_at)
            examples.append(
                EvaluationExample(
                    index=index,
                    kickoff_at=actual_match.kickoff_at,
                    features=feature_state.features(
                        target, actual_match.kickoff_at, components
                    ),
                    components=components,
                    actual=outcome(actual_match),
                )
            )
        for _, actual_match in same_kickoff:
            model_state.update(actual_match)
            feature_state.update(actual_match)
    return examples


def fit_model(
    examples: list[EvaluationExample], feature_names: tuple[str, ...]
) -> SoftmaxModel:
    model = SoftmaxModel(feature_names)
    model.fit(
        [TrainingExample(features=example.features, actual=example.actual) for example in examples]
    )
    return model


def ml_or_fallback(
    model: SoftmaxModel | None, example: EvaluationExample
) -> dict[str, float]:
    if model is None:
        return example.components["dixon_coles"]
    return model.predict(example.features)


def learn_ensemble_weights(
    rows: list[tuple[dict[str, dict[str, float]], str]],
    component_names: tuple[str, ...],
    step: float,
) -> dict[str, float]:
    units = round(1.0 / step)
    best_weights: dict[str, float] | None = None
    best_metric = (math.inf, math.inf)
    for allocation in nonnegative_compositions(units, len(component_names)):
        weights = {
            name: allocated / units
            for name, allocated in zip(component_names, allocation, strict=True)
        }
        score = metrics(
            [(blend_components(components, weights), actual) for components, actual in rows]
        )
        candidate = (score["log_loss"], score["brier_score"])
        if candidate < best_metric:
            best_metric = candidate
            best_weights = weights
    if best_weights is None:
        raise ValueError("ensemble weights require validation rows")
    return best_weights


def nonnegative_compositions(total: int, parts: int) -> Iterator[tuple[int, ...]]:
    if parts == 1:
        yield (total,)
        return
    for first in range(total + 1):
        for remainder in nonnegative_compositions(total - first, parts - 1):
            yield (first, *remainder)


def blend_components(
    components: dict[str, dict[str, float]], weights: dict[str, float]
) -> dict[str, float]:
    return {
        outcome_name: sum(
            weight * components[component_name][outcome_name]
            for component_name, weight in weights.items()
        )
        for outcome_name in ("home", "draw", "away")
    }


def target_from_match(match: MatchRecord) -> TargetMatch:
    return TargetMatch(
        match_id=match.match_id,
        league_id=match.league_id,
        season=match.season,
        round=match.round,
        competition_type=match.competition_type,
        kickoff_at=match.kickoff_at,
        kickoff_precision=match.kickoff_precision,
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
