from datetime import UTC, datetime, timedelta

import pytest
from fastapi.testclient import TestClient
from pydantic import ValidationError

from app.main import app
from app.models import (
    ExpectedGoals,
    elo_model,
    low_score_factor,
    predict,
    score_matrix,
)
from app.schemas import MatchRecord, PredictionRequest, TargetMatch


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
    assert all(value >= 0 for row in matrix for value in row)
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
    assert sum(prediction["btts"].values()) == pytest.approx(1.0)
    thresholds = prediction["over_under"]
    assert thresholds["1.5"]["over"] >= thresholds["2.5"]["over"]
    assert thresholds["2.5"]["over"] >= thresholds["3.5"]["over"]
    for market in thresholds.values():
        assert market["over"] + market["under"] == pytest.approx(1.0)
    scorelines = prediction["most_likely_scorelines"]
    assert scorelines == sorted(scorelines, key=lambda item: item["probability"], reverse=True)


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
    client = TestClient(app)
    response = client.post("/predict", json=request(20).model_dump(mode="json"))
    assert response.status_code == 200
    body = response.json()
    assert body["model"]["version"] == "1.0.0"
    assert "responsibly" in body["disclaimer"]
