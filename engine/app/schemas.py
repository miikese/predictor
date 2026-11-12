from datetime import datetime
from typing import Literal

from pydantic import BaseModel, Field, model_validator


class MatchRecord(BaseModel):
    match_id: int
    league_id: int
    season: str | None = None
    round: str | None = None
    competition_type: str | None = None
    kickoff_at: datetime
    kickoff_precision: Literal["date", "time"] = "time"
    home_team_id: int
    away_team_id: int
    home_team: str
    away_team: str
    home_score: int = Field(ge=0)
    away_score: int = Field(ge=0)


class TargetMatch(BaseModel):
    match_id: int
    league_id: int
    season: str | None = None
    round: str | None = None
    competition_type: str | None = None
    kickoff_at: datetime
    kickoff_precision: Literal["date", "time"] = "time"
    home_team_id: int
    away_team_id: int
    home_team: str
    away_team: str


class PredictionRequest(BaseModel):
    target: TargetMatch
    input_cutoff: datetime
    history: list[MatchRecord]

    @model_validator(mode="after")
    def history_precedes_cutoff(self) -> "PredictionRequest":
        if any(match.kickoff_at >= self.input_cutoff for match in self.history):
            raise ValueError("all history must precede input_cutoff")
        if self.input_cutoff > self.target.kickoff_at:
            raise ValueError("input_cutoff must not be after target kickoff")
        return self


class EvaluationRequest(BaseModel):
    matches: list[MatchRecord]
    holdout_fraction: float = Field(default=0.2, gt=0, lt=0.5)
