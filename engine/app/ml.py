from __future__ import annotations

import math
from dataclasses import dataclass

OUTCOMES = ("home", "draw", "away")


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

    def fit(self, examples: list[TrainingExample], epochs: int = 60) -> None:
        if not examples:
            return
        for epoch in range(epochs):
            learning_rate = 0.035 / math.sqrt(1.0 + epoch / 8.0)
            for example in examples:
                self._update(example, learning_rate)

    def predict(self, features: dict[str, float | None]) -> dict[str, float]:
        logits = {}
        for outcome in OUTCOMES:
            weights = self.weights[outcome]
            score = weights["intercept"]
            for name in self.feature_names:
                value = features[name]
                if value is None:
                    score += weights[f"{name}__missing"]
                else:
                    score += weights[name] * value
            logits[outcome] = score
        maximum = max(logits.values())
        exponentials = {name: math.exp(value - maximum) for name, value in logits.items()}
        total = sum(exponentials.values())
        return {name: value / total for name, value in exponentials.items()}

    def parameters(self) -> dict[str, object]:
        return {"feature_names": list(self.feature_names), "weights": self.weights}

    def _update(self, example: TrainingExample, learning_rate: float) -> None:
        probabilities = self.predict(example.features)
        regularization = 0.0002
        for outcome in OUTCOMES:
            observed = 1.0 if example.actual == outcome else 0.0
            error = observed - probabilities[outcome]
            weights = self.weights[outcome]
            weights["intercept"] += learning_rate * (
                error - regularization * weights["intercept"]
            )
            for name in self.feature_names:
                value = example.features[name]
                active_name = name if value is not None else f"{name}__missing"
                active_value = value if value is not None else 1.0
                weights[active_name] += learning_rate * (
                    error * active_value - regularization * weights[active_name]
                )
