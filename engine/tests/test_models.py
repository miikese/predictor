from datetime import UTC, datetime, timedelta

import pytest
from pydantic import ValidationError

from app.evaluation import build_examples, evaluate, learn_ensemble_weights, target_from_match
from app.features import phase3_features
from app.main import create_prediction
from app.ml import SoftmaxModel
from app.models import (
    ExpectedGoals,
    current_model,
    dixon_coles_expected_goals,
    elo_model,
    estimate_rho,
    low_score_factor,
    matrix_markets,
    poisson_expected_goals,
    predict,
    score_matrix,
)
from app.schemas import EvaluationRequest, MatchRecord, PredictionRequest, TargetMatch


def history(count: int) -> list[MatchRecord]:
    start = datetime(2024, 1, 1, tzinfo=UTC)
    matches = []
    for index in range(count):
        home = 10 + index % 4
        away = 10 + (index + 1) % 4
        matches.append(
            MatchRecord(
                match_id=index + 1,
                league_id=1,
                season="2024",
                round=str(index // 2 + 1),
                competition_type="league",
                kickoff_at=start + timedelta(days=index * 3),
                home_team_id=home,
                away_team_id=away,
                home_team=f"Team {home}",
                away_team=f"Team {away}",
                home_score=(index * 2) % 4,
                away_score=(index + 1) % 3,
            )
        )
    return matches


def request(count: int) -> PredictionRequest:
    matches = history(count)
    kickoff = datetime(2026, 1, 1, tzinfo=UTC)
    return PredictionRequest(
        target=TargetMatch(
            match_id=999,
            league_id=1,
            kickoff_at=kickoff,
            home_team_id=10,
            away_team_id=11,
            home_team="Team 10",
            away_team="Team 11",
        ),
        input_cutoff=kickoff - timedelta(hours=1),
        history=matches,
    )


def test_scoreline_matrix_is_nonnegative_and_normalized() -> None:
    matrix = score_matrix(ExpectedGoals(home=1.7, away=1.1), rho=-0.05)
    assert all(0 <= value <= 1 for row in matrix for value in row)
    assert sum(sum(row) for row in matrix) == pytest.approx(1.0)


def test_dixon_coles_low_score_correction_targets_only_low_scores() -> None:
    assert low_score_factor(0, 0, 1.5, 1.0, -0.05) != 1.0
    assert low_score_factor(1, 1, 1.5, 1.0, -0.05) != 1.0
    assert low_score_factor(2, 1, 1.5, 1.0, -0.05) == 1.0


def test_full_prediction_probability_rules() -> None:
    result = predict(request(60))
    prediction = result["prediction"]
    assert result["status"] == "predicted"
    assert prediction["expected_goals"]["home"] > 0
    assert prediction["expected_goals"]["away"] > 0
    assert sum(prediction["1x2"].values()) == pytest.approx(1.0)
    assert all(0 <= value <= 1 for value in prediction["1x2"].values())
    assert prediction["1x2"] == prediction["models"]["dixon_coles"]["1x2"]
    assert sum(prediction["btts"].values()) == pytest.approx(1.0)
    thresholds = prediction["over_under"]
    assert thresholds["1.5"]["over"] >= thresholds["2.5"]["over"]
    assert thresholds["2.5"]["over"] >= thresholds["3.5"]["over"]
    for market in thresholds.values():
        assert market["over"] + market["under"] == pytest.approx(1.0)
    scorelines = prediction["most_likely_scorelines"]
    assert scorelines == sorted(scorelines, key=lambda item: item["probability"], reverse=True)


def test_identical_inputs_and_model_version_are_deterministic() -> None:
    prediction_request = request(60)
    assert predict(prediction_request) == predict(prediction_request)


def test_current_model_exposes_historical_reliability() -> None:
    model = current_model()
    validation = model["parameters"]["historical_validation"]
    assert model["version"] == "1.1.0"
    assert validation["evaluated_matches"] == 2500
    assert validation["log_loss"] < validation["baseline_log_loss"]


def test_elo_history_is_chronological_and_finite() -> None:
    prediction_request = request(60)
    result = elo_model(prediction_request.history, prediction_request.target)
    assert len(result["history"]) == 120
    assert result["history"][0]["as_of"] <= result["history"][-1]["as_of"]
    assert all(
        value == value and abs(value) < 10000
        for row in result["history"]
        for value in (row["rating_before"], row["rating_after"])
    )
    assert sum(result["1x2"].values()) == pytest.approx(1.0)


def test_thin_data_uses_low_confidence_fallback() -> None:
    result = predict(request(20))
    assert result["status"] == "fallback"
    assert result["confidence"] == "low"
    assert result["data_quality"] == "limited"
    assert result["prediction"] is not None


def test_very_thin_data_is_insufficient() -> None:
    result = predict(request(5))
    assert result["status"] == "insufficient_data"
    assert result["data_quality"] == "insufficient"
    assert result["prediction"] is None


def test_history_at_or_after_cutoff_is_rejected() -> None:
    prediction_request = request(10)
    leaked = prediction_request.history[0].model_copy(
        update={"kickoff_at": prediction_request.input_cutoff}
    )
    with pytest.raises(ValidationError):
        PredictionRequest(
            target=prediction_request.target,
            input_cutoff=prediction_request.input_cutoff,
            history=[leaked],
        )


def test_predict_endpoint_returns_disclaimer_and_model_version() -> None:
    body = create_prediction(request(20))
    assert body["model"]["version"] == "1.1.0"
    assert "responsibly" in body["disclaimer"]


def test_phase3_features_ignore_matches_at_or_after_cutoff() -> None:
    prediction_request = request(20)
    components = {
        "poisson": {"home": 0.4, "draw": 0.3, "away": 0.3},
        "dixon_coles": {"home": 0.45, "draw": 0.3, "away": 0.25},
        "elo": {"home": 0.42, "draw": 0.28, "away": 0.3},
    }
    expected = phase3_features(
        prediction_request.history,
        prediction_request.target,
        prediction_request.input_cutoff,
        components,
    )
    leaked = MatchRecord(
        match_id=1000,
        league_id=1,
        kickoff_at=prediction_request.input_cutoff,
        home_team_id=10,
        away_team_id=11,
        home_team="Team 10",
        away_team="Team 11",
        home_score=20,
        away_score=0,
    )
    actual = phase3_features(
        [*prediction_request.history, leaked],
        prediction_request.target,
        prediction_request.input_cutoff,
        components,
    )
    assert actual == expected


def test_phase3_missing_observations_remain_none() -> None:
    prediction_request = request(0)
    components = {
        "poisson": {"home": 0.4, "draw": 0.3, "away": 0.3},
        "dixon_coles": {"home": 0.45, "draw": 0.3, "away": 0.25},
        "elo": {"home": 0.42, "draw": 0.28, "away": 0.3},
    }
    features = phase3_features(
        [], prediction_request.target, prediction_request.input_cutoff, components
    )
    assert features["form_points_difference"] is None
    assert features["rest_days_difference"] is None
    assert features["head_to_head_points"] is None
    assert features["season_home_win_rate"] is None


def test_ml_missing_indicator_is_distinct_from_numeric_zero() -> None:
    model = SoftmaxModel(("feature",))
    model.weights["home"]["feature"] = 2.0
    model.weights["home"]["feature__missing"] = -2.0
    missing = model.predict({"feature": None})
    numeric_zero = model.predict({"feature": 0.0})
    assert missing != numeric_zero


def test_historical_example_does_not_use_target_result() -> None:
    matches = history(41)
    changed = [*matches[:-1], matches[-1].model_copy(update={"home_score": 9, "away_score": 0})]
    original_example = build_examples(matches)[0]
    changed_example = build_examples(changed)[0]
    assert changed_example.features == original_example.features
    assert changed_example.components == original_example.components


def test_historical_example_ignores_other_results_at_same_kickoff() -> None:
    matches = history(42)
    shared_kickoff = matches[39].kickoff_at
    matches[40] = matches[40].model_copy(update={"kickoff_at": shared_kickoff})
    changed = [
        *matches[:39],
        matches[39].model_copy(update={"home_score": 12, "away_score": 0}),
        *matches[40:],
    ]
    original_example = build_examples(matches)[0]
    changed_example = build_examples(changed)[0]
    assert original_example.index == 40
    assert changed_example.features == original_example.features
    assert changed_example.components == original_example.components


def test_incremental_components_match_reference_models() -> None:
    matches = history(41)
    example = build_examples(matches)[0]
    target = target_from_match(matches[40])
    prior = matches[:40]
    poisson = matrix_markets(
        score_matrix(poisson_expected_goals(prior, target, matches[40].kickoff_at))
    )["1x2"]
    dc_expected = dixon_coles_expected_goals(prior, target, matches[40].kickoff_at)
    dixon_coles = matrix_markets(
        score_matrix(dc_expected, estimate_rho(prior, matches[40].kickoff_at))
    )["1x2"]
    elo = elo_model(prior, target, include_history=False)["1x2"]
    for name, expected in {
        "poisson": poisson,
        "dixon_coles": dixon_coles,
        "elo": elo,
    }.items():
        assert example.components[name] == pytest.approx(expected)


def test_evaluation_uses_small_chronological_fixture() -> None:
    report = evaluate(EvaluationRequest(matches=history(70), holdout_fraction=0.2))
    assert report["evaluated_matches"] == 20
    assert report["metrics"]["dixon_coles"]["log_loss"] > 0
    assert report["metrics"]["phase2_fixed_ensemble"]["log_loss"] > 0
    assert report["metrics"]["ml_form"] == report["metrics"]["dixon_coles"]


def test_learned_ensemble_weights_are_nonnegative_and_normalized() -> None:
    components = {
        "poisson": {"home": 0.4, "draw": 0.3, "away": 0.3},
        "dixon_coles": {"home": 0.5, "draw": 0.25, "away": 0.25},
        "elo": {"home": 0.45, "draw": 0.3, "away": 0.25},
        "ml": {"home": 0.55, "draw": 0.25, "away": 0.2},
    }
    weights = learn_ensemble_weights(
        [(components, "home"), (components, "draw")],
        ("poisson", "dixon_coles", "elo", "ml"),
        0.1,
    )
    assert all(weight >= 0 for weight in weights.values())
    assert sum(weights.values()) == pytest.approx(1.0)
