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
    phase3_features,
)
from app.ml import SoftmaxModel, TrainingExample
from app.models import (
    MIN_FULL_MODEL_MATCHES,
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

MIN_ML_FIT_EXAMPLES = 100
ENSEMBLE_GRID_STEP = 0.05
FEATURE_SETS = {
    "ml_base_models": BASE_MODEL_FEATURES,
    "ml_plus_form": (*BASE_MODEL_FEATURES, *FORM_FEATURES),
    "ml_plus_venue": (*BASE_MODEL_FEATURES, *FORM_FEATURES, *VENUE_FEATURES),
    "ml_plus_schedule": (
        *BASE_MODEL_FEATURES,
        *FORM_FEATURES,
        *VENUE_FEATURES,
        *SCHEDULE_FEATURES,
    ),
    "ml_plus_head_to_head": (
        *BASE_MODEL_FEATURES,
        *FORM_FEATURES,
        *VENUE_FEATURES,
        *SCHEDULE_FEATURES,
        *HEAD_TO_HEAD_FEATURES,
    ),
    "ml_plus_competition": (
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
    features: dict[str, float | None]
    components: dict[str, dict[str, float]]
    actual: str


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
        initial = matches[:split]
        baseline = outcome_rates(initial)
        validation_count = max(20, int(split * request.holdout_fraction))
        validation_start = max(MIN_FULL_MODEL_MATCHES, split - validation_count)
        examples = build_examples(matches)
        fit_examples = [example for example in examples if example.index < validation_start]
        validation_examples = [
            example for example in examples if validation_start <= example.index < split
        ]
        outer_examples = [example for example in examples if example.index >= split]

        ml_supported = len(fit_examples) >= MIN_ML_FIT_EXAMPLES
        for feature_set_name, feature_names in FEATURE_SETS.items():
            validation_model = fit_model(fit_examples, feature_names) if ml_supported else None
            outer_model = (
                fit_model(fit_examples + validation_examples, feature_names)
                if ml_supported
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

        league_reports.append(
            {
                "league_id": league_id,
                "training_matches": split,
                "internal_validation_matches": len(validation_examples),
                "test_matches": len(outer_examples),
                "ml_fit_examples": len(fit_examples),
                "ml_supported": ml_supported,
            }
        )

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
            "name": MODEL_NAME,
            "version": MODEL_VERSION,
            "algorithm": "poisson+dixon-coles+elo+phase3-candidate-evaluation",
            "parameters": {
                **model_parameters(),
                "minimum_ml_fit_examples": MIN_ML_FIT_EXAMPLES,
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
            "ml_improves_holdout": (
                all_metrics[selected_ml]["log_loss"]
                < all_metrics["dixon_coles"]["log_loss"]
            ),
            "ensemble_weights": weights,
            "ensemble_improves_holdout": (
                all_metrics["learned_ensemble"]["log_loss"]
                < all_metrics["dixon_coles"]["log_loss"]
            ),
        },
        "leagues": league_reports,
    }


def build_examples(matches: list[MatchRecord]) -> list[EvaluationExample]:
    examples = []
    first = min(MIN_FULL_MODEL_MATCHES, len(matches))
    for index in range(first, len(matches)):
        actual_match = matches[index]
        history = matches[:index]
        target = target_from_match(actual_match)
        components = component_probabilities(history, target, actual_match.kickoff_at)
        examples.append(
            EvaluationExample(
                index=index,
                features=phase3_features(
                    history,
                    target,
                    actual_match.kickoff_at,
                    components,
                ),
                components=components,
                actual=outcome(actual_match),
            )
        )
    return examples


def component_probabilities(
    history: list[MatchRecord], target: TargetMatch, cutoff: datetime
) -> dict[str, dict[str, float]]:
    poisson = matrix_markets(
        score_matrix(poisson_expected_goals(history, target, cutoff))
    )["1x2"]
    dc_expected = dixon_coles_expected_goals(history, target, cutoff)
    dixon_coles = matrix_markets(
        score_matrix(dc_expected, estimate_rho(history, cutoff))
    )["1x2"]
    elo = elo_model(history, target, include_history=False)["1x2"]
    return {"poisson": poisson, "dixon_coles": dixon_coles, "elo": elo}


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
    for allocation in positive_compositions(units, len(component_names)):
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


def positive_compositions(total: int, parts: int) -> Iterator[tuple[int, ...]]:
    for dividers in itertools.combinations(range(1, total), parts - 1):
        points = (0, *dividers, total)
        yield tuple(points[index + 1] - points[index] for index in range(parts))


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
