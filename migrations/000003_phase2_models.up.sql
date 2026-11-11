CREATE TABLE elo_rating_history (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    model_version_id BIGINT NOT NULL REFERENCES model_versions(id),
    league_id BIGINT NOT NULL REFERENCES leagues(id),
    team_id BIGINT NOT NULL REFERENCES teams(id),
    match_id BIGINT NOT NULL REFERENCES matches(id),
    rating_before DOUBLE PRECISION NOT NULL,
    rating_after DOUBLE PRECISION NOT NULL,
    as_of TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (model_version_id, team_id, match_id)
);

CREATE TABLE model_evaluations (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    model_version_id BIGINT NOT NULL REFERENCES model_versions(id),
    evaluated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    holdout_strategy TEXT NOT NULL,
    evaluated_matches INTEGER NOT NULL CHECK (evaluated_matches >= 0),
    metrics JSONB NOT NULL,
    details JSONB NOT NULL DEFAULT '{}'::JSONB
);

CREATE INDEX elo_rating_history_team_as_of_idx
    ON elo_rating_history (team_id, as_of DESC);
CREATE INDEX model_evaluations_version_idx
    ON model_evaluations (model_version_id, evaluated_at DESC);
