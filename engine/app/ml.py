from __future__ import annotations

import math
from dataclasses import dataclass

OUTCOMES = ("home", "draw", "away")
DEFAULT_EPOCHS = 8


@dataclass(frozen=True)
class TrainingExample:
    features: dict[str, float | None]
    actual: str


class SoftmaxModel:
    """Small dependency-free multinomial model with explicit missingness weights."""

    def __init__(self, feature_names: tuple[str, ...]) -> None:
        self.feature_names = feature_names
        self.weights = {
            outcome: {
                "intercept": 0.0,
                **{name: 0.0 for name in feature_names},
                **{f"{name}__missing": 0.0 for name in feature_names},
            }
            for outcome in OUTCOMES
        }

    def fit(self, examples: list[TrainingExample], epochs: int = DEFAULT_EPOCHS) -> None:
        if not examples:
            return
        encoded = [
            (self._encode(example.features), example.actual) for example in examples
        ]
        for epoch in range(epochs):
            learning_rate = 0.035 / math.sqrt(1.0 + epoch / 8.0)
            for active_features, actual in encoded:
                self._update(active_features, actual, learning_rate)

    def predict(self, features: dict[str, float | None]) -> dict[str, float]:
        return self._encoded_probabilities(self._encode(features))

    def parameters(self) -> dict[str, object]:
        return {"feature_names": list(self.feature_names), "weights": self.weights}

    def _encode(self, features: dict[str, float | None]) -> list[tuple[str, float]]:
        active = []
        for name in self.feature_names:
            value = features[name]
            active.append(
                (name, value) if value is not None else (f"{name}__missing", 1.0)
            )
        return active

    def _encoded_probabilities(
        self, active_features: list[tuple[str, float]]
    ) -> dict[str, float]:
        logits = {
            outcome: self.weights[outcome]["intercept"]
            + sum(self.weights[outcome][name] * value for name, value in active_features)
            for outcome in OUTCOMES
        }
        maximum = max(logits.values())
        exponentials = {name: math.exp(value - maximum) for name, value in logits.items()}
        total = sum(exponentials.values())
        return {name: value / total for name, value in exponentials.items()}

    def _update(
        self,
        active_features: list[tuple[str, float]],
        actual: str,
        learning_rate: float,
    ) -> None:
        probabilities = self._encoded_probabilities(active_features)
        regularization = 0.0002
        for outcome in OUTCOMES:
            observed = 1.0 if actual == outcome else 0.0
            error = observed - probabilities[outcome]
            weights = self.weights[outcome]
            weights["intercept"] += learning_rate * (
                error - regularization * weights["intercept"]
            )
            for name, value in active_features:
                weights[name] += learning_rate * (
                    error * value - regularization * weights[name]
                )
