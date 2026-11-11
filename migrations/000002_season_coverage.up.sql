CREATE TABLE league_season_coverage (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    league_id BIGINT NOT NULL REFERENCES leagues(id) ON DELETE CASCADE,
    provider_id BIGINT NOT NULL REFERENCES data_providers(id),
    season TEXT NOT NULL,
    access_status TEXT NOT NULL CHECK (access_status IN ('accessible', 'refused', 'unavailable')),
    match_count INTEGER NOT NULL DEFAULT 0 CHECK (match_count >= 0),
    error_message TEXT,
    checked_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (league_id, provider_id, season)
);

CREATE INDEX league_season_coverage_league_idx
    ON league_season_coverage (league_id, season DESC);
