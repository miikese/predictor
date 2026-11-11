CREATE TABLE data_providers (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    code TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    provider_type TEXT NOT NULL CHECK (provider_type IN ('api', 'csv')),
    base_url TEXT,
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    priority SMALLINT NOT NULL DEFAULT 100,
    rate_limit_per_minute INTEGER CHECK (rate_limit_per_minute IS NULL OR rate_limit_per_minute > 0),
    daily_request_limit INTEGER CHECK (daily_request_limit IS NULL OR daily_request_limit > 0),
    quota_used INTEGER NOT NULL DEFAULT 0 CHECK (quota_used >= 0),
    quota_remaining INTEGER CHECK (quota_remaining IS NULL OR quota_remaining >= 0),
    quota_reset_at TIMESTAMPTZ,
    health_status TEXT NOT NULL DEFAULT 'disabled'
        CHECK (health_status IN ('disabled', 'unknown', 'healthy', 'degraded', 'unavailable')),
    last_success_at TIMESTAMPTZ,
    last_failure_at TIMESTAMPTZ,
    consecutive_failures INTEGER NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE leagues (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_provider_id BIGINT NOT NULL REFERENCES data_providers(id),
    source_external_id TEXT NOT NULL,
    name TEXT NOT NULL,
    normalized_name TEXT NOT NULL,
    country_code TEXT NOT NULL DEFAULT '',
    country_name TEXT NOT NULL DEFAULT '',
    competition_type TEXT NOT NULL DEFAULT 'league'
        CHECK (competition_type IN ('league', 'cup', 'playoffs', 'super_cup', 'other')),
    gender TEXT NOT NULL DEFAULT 'unknown'
        CHECK (gender IN ('men', 'women', 'mixed', 'unknown')),
    age_group TEXT NOT NULL DEFAULT 'senior',
    current_season TEXT,
    provider_refs JSONB NOT NULL DEFAULT '{}'::JSONB,
    coverage JSONB NOT NULL DEFAULT '{}'::JSONB,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (source_provider_id, source_external_id),
    UNIQUE (country_code, normalized_name, competition_type, gender, age_group)
);

CREATE TABLE teams (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_provider_id BIGINT NOT NULL REFERENCES data_providers(id),
    source_external_id TEXT NOT NULL,
    name TEXT NOT NULL,
    normalized_name TEXT NOT NULL,
    short_name TEXT,
    country_code TEXT NOT NULL DEFAULT '',
    country_name TEXT NOT NULL DEFAULT '',
    gender TEXT NOT NULL DEFAULT 'unknown'
        CHECK (gender IN ('men', 'women', 'mixed', 'unknown')),
    age_group TEXT NOT NULL DEFAULT 'senior',
    crest_url TEXT,
    provider_refs JSONB NOT NULL DEFAULT '{}'::JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (source_provider_id, source_external_id),
    UNIQUE (country_code, normalized_name, gender, age_group)
);

CREATE TABLE matches (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_provider_id BIGINT NOT NULL REFERENCES data_providers(id),
    source_external_id TEXT NOT NULL,
    league_id BIGINT NOT NULL REFERENCES leagues(id),
    season TEXT NOT NULL,
    round TEXT,
    kickoff_at TIMESTAMPTZ NOT NULL,
    kickoff_precision TEXT NOT NULL DEFAULT 'time' CHECK (kickoff_precision IN ('date', 'time')),
    status TEXT NOT NULL CHECK (status IN (
        'scheduled', 'timed', 'in_progress', 'paused', 'finished',
        'postponed', 'suspended', 'cancelled', 'awarded', 'unknown'
    )),
    home_team_id BIGINT NOT NULL REFERENCES teams(id),
    away_team_id BIGINT NOT NULL REFERENCES teams(id),
    home_score SMALLINT CHECK (home_score IS NULL OR home_score >= 0),
    away_score SMALLINT CHECK (away_score IS NULL OR away_score >= 0),
    provider_refs JSONB NOT NULL DEFAULT '{}'::JSONB,
    raw_checksum TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (home_team_id <> away_team_id),
    CHECK ((home_score IS NULL) = (away_score IS NULL)),
    UNIQUE (source_provider_id, source_external_id),
    UNIQUE (league_id, season, home_team_id, away_team_id, kickoff_at)
);

CREATE TABLE provider_sync_logs (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider_id BIGINT NOT NULL REFERENCES data_providers(id),
    operation TEXT NOT NULL,
    scope TEXT,
    status TEXT NOT NULL CHECK (status IN ('running', 'success', 'partial', 'failed', 'skipped')),
    started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at TIMESTAMPTZ,
    request_count INTEGER NOT NULL DEFAULT 0 CHECK (request_count >= 0),
    records_received INTEGER NOT NULL DEFAULT 0 CHECK (records_received >= 0),
    records_created INTEGER NOT NULL DEFAULT 0 CHECK (records_created >= 0),
    records_updated INTEGER NOT NULL DEFAULT 0 CHECK (records_updated >= 0),
    records_skipped INTEGER NOT NULL DEFAULT 0 CHECK (records_skipped >= 0),
    missing_fields JSONB NOT NULL DEFAULT '{}'::JSONB,
    error_code TEXT,
    error_message TEXT,
    metadata JSONB NOT NULL DEFAULT '{}'::JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE model_versions (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name TEXT NOT NULL,
    version TEXT NOT NULL,
    algorithm TEXT NOT NULL,
    parameters JSONB NOT NULL DEFAULT '{}'::JSONB,
    training_data_cutoff TIMESTAMPTZ,
    dataset_fingerprint TEXT,
    code_revision TEXT,
    active BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (name, version)
);

CREATE TABLE predictions (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    match_id BIGINT NOT NULL REFERENCES matches(id),
    model_version_id BIGINT NOT NULL REFERENCES model_versions(id),
    generated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    input_data_cutoff TIMESTAMPTZ NOT NULL,
    confidence_tier TEXT NOT NULL CHECK (confidence_tier IN ('high', 'medium', 'low')),
    data_quality_status TEXT NOT NULL
        CHECK (data_quality_status IN ('good', 'limited', 'insufficient')),
    output JSONB NOT NULL,
    supersedes_prediction_id BIGINT REFERENCES predictions(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (input_data_cutoff <= generated_at),
    UNIQUE (match_id, model_version_id, generated_at)
);

CREATE INDEX matches_kickoff_idx ON matches (kickoff_at);
CREATE INDEX matches_league_kickoff_idx ON matches (league_id, kickoff_at);
CREATE INDEX matches_home_kickoff_idx ON matches (home_team_id, kickoff_at);
CREATE INDEX matches_away_kickoff_idx ON matches (away_team_id, kickoff_at);
CREATE INDEX matches_status_idx ON matches (status);
CREATE INDEX leagues_enabled_idx ON leagues (enabled) WHERE enabled;
CREATE INDEX provider_sync_logs_provider_started_idx ON provider_sync_logs (provider_id, started_at DESC);
CREATE INDEX predictions_match_generated_idx ON predictions (match_id, generated_at DESC);
CREATE INDEX leagues_provider_refs_idx ON leagues USING GIN (provider_refs);
CREATE INDEX teams_provider_refs_idx ON teams USING GIN (provider_refs);

CREATE FUNCTION reject_prediction_mutation() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'stored predictions are immutable';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER predictions_immutable_update
BEFORE UPDATE OR DELETE ON predictions
FOR EACH ROW EXECUTE FUNCTION reject_prediction_mutation();
