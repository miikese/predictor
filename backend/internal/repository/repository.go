package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"betpredictor/backend/internal/domain"
	"betpredictor/backend/internal/providers/httpclient"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	pool *pgxpool.Pool
}

func Open(ctx context.Context, databaseURL string) (*Repository, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Repository{pool: pool}, nil
}

func (r *Repository) Close()                         { r.pool.Close() }
func (r *Repository) Ping(ctx context.Context) error { return r.pool.Ping(ctx) }

func (r *Repository) Migrate(ctx context.Context, directory string) error {
	if _, err := r.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
        version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
    )`); err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(directory, "*.up.sql"))
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, file := range files {
		version := strings.TrimSuffix(filepath.Base(file), ".up.sql")
		var exists bool
		if err := r.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version=$1)", version).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		sqlBytes, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		tx, err := r.pool.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, string(sqlBytes)); err == nil {
			_, err = tx.Exec(ctx, "INSERT INTO schema_migrations(version) VALUES ($1)", version)
		}
		if err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("apply migration %s: %w", version, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

type ProviderSpec struct {
	Code               string
	Name               string
	Type               string
	BaseURL            string
	Enabled            bool
	Priority           int
	RateLimitPerMinute *int
	DailyLimit         *int
}

func (r *Repository) UpsertProvider(ctx context.Context, spec ProviderSpec) error {
	health := "disabled"
	if spec.Enabled {
		health = "unknown"
	}
	_, err := r.pool.Exec(ctx, `
        INSERT INTO data_providers
            (code, name, provider_type, base_url, enabled, priority, rate_limit_per_minute, daily_request_limit, health_status)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
        ON CONFLICT (code) DO UPDATE SET
            name=EXCLUDED.name, provider_type=EXCLUDED.provider_type, base_url=EXCLUDED.base_url,
            enabled=EXCLUDED.enabled, priority=EXCLUDED.priority,
            rate_limit_per_minute=EXCLUDED.rate_limit_per_minute,
            daily_request_limit=EXCLUDED.daily_request_limit,
			health_status=CASE
				WHEN NOT EXCLUDED.enabled THEN 'disabled'
				WHEN NOT data_providers.enabled THEN 'unknown'
				ELSE data_providers.health_status
			END,
            updated_at=NOW()`, spec.Code, spec.Name, spec.Type, spec.BaseURL, spec.Enabled,
		spec.Priority, spec.RateLimitPerMinute, spec.DailyLimit, health)
	return err
}

type ProviderBudget struct {
	repo       *Repository
	code       string
	dailyLimit int
	mu         sync.RWMutex
	quota      domain.Quota
}

func NewProviderBudget(repo *Repository, code string, dailyLimit int) *ProviderBudget {
	budget := &ProviderBudget{repo: repo, code: code, dailyLimit: dailyLimit}
	if dailyLimit > 0 {
		limit := dailyLimit
		budget.quota.Limit = &limit
	}
	return budget
}

func (b *ProviderBudget) Reserve(ctx context.Context) error {
	if b.dailyLimit == 0 {
		return nil
	}
	var used, remaining int
	var reset time.Time
	err := b.repo.pool.QueryRow(ctx, `
        UPDATE data_providers SET
            quota_used = CASE WHEN quota_reset_at IS NULL OR quota_reset_at <= NOW() THEN 1 ELSE quota_used + 1 END,
            quota_remaining = $2 - CASE WHEN quota_reset_at IS NULL OR quota_reset_at <= NOW() THEN 1 ELSE quota_used + 1 END,
            quota_reset_at = CASE WHEN quota_reset_at IS NULL OR quota_reset_at <= NOW()
                THEN date_trunc('day', NOW() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' + INTERVAL '1 day'
                ELSE quota_reset_at END,
            updated_at = NOW()
        WHERE code=$1 AND enabled
          AND (quota_reset_at IS NULL OR quota_reset_at <= NOW() OR quota_used < $2)
        RETURNING quota_used, quota_remaining, quota_reset_at`, b.code, b.dailyLimit).Scan(&used, &remaining, &reset)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpclient.ErrQuotaExhausted
	}
	if err != nil {
		return err
	}
	b.setQuota(remaining, reset)
	return nil
}

func (b *ProviderBudget) UpdateRemaining(ctx context.Context, remaining int) error {
	_, err := b.repo.pool.Exec(ctx, `UPDATE data_providers SET quota_remaining=$2, updated_at=NOW() WHERE code=$1`, b.code, remaining)
	b.mu.Lock()
	b.quota.Remaining = intPointer(remaining)
	b.mu.Unlock()
	return err
}

func (b *ProviderBudget) Snapshot() domain.Quota {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.quota
}

func (b *ProviderBudget) Load(ctx context.Context) error {
	var limit, remaining *int
	var reset *time.Time
	err := b.repo.pool.QueryRow(ctx, `SELECT daily_request_limit, quota_remaining, quota_reset_at FROM data_providers WHERE code=$1`, b.code).Scan(&limit, &remaining, &reset)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.quota = domain.Quota{Limit: limit, Remaining: remaining, ResetAt: reset}
	b.mu.Unlock()
	return nil
}

func (b *ProviderBudget) setQuota(remaining int, reset time.Time) {
	b.mu.Lock()
	b.quota.Remaining = intPointer(remaining)
	b.quota.ResetAt = &reset
	b.mu.Unlock()
}

func intPointer(value int) *int { return &value }

func (r *Repository) ProviderID(ctx context.Context, code string) (int64, error) {
	var id int64
	err := r.pool.QueryRow(ctx, "SELECT id FROM data_providers WHERE code=$1", code).Scan(&id)
	return id, err
}

func (r *Repository) SaveLeagues(ctx context.Context, providerCode string, leagues []domain.League) (int, error) {
	providerID, err := r.ProviderID(ctx, providerCode)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, league := range leagues {
		if _, err := r.upsertLeague(ctx, r.pool, providerID, providerCode, league); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

type dbTX interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (r *Repository) upsertLeague(ctx context.Context, db dbTX, providerID int64, providerCode string, league domain.League) (int64, error) {
	if league.ExternalID == "" || league.Name == "" {
		return 0, fmt.Errorf("league external ID and name are required")
	}
	providerRefs, _ := json.Marshal(map[string]string{providerCode: league.ExternalID})
	coverage, _ := json.Marshal(map[string]map[string]bool{providerCode: league.Coverage})
	var existingID int64
	err := db.QueryRow(ctx, `
        UPDATE leagues SET
			name=$3,
			current_season=COALESCE($4, current_season),
			provider_refs=provider_refs || $5,
			coverage=coverage || $6,
            updated_at=NOW()
        WHERE source_provider_id=$1 AND source_external_id=$2
		RETURNING id`, providerID, league.ExternalID, league.Name,
		nullIfEmpty(league.CurrentSeason), providerRefs, coverage).Scan(&existingID)
	if err == nil {
		return existingID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	competitionType := league.Type
	if competitionType == "" {
		competitionType = "other"
	}
	gender := valueOr(league.Gender, "unknown")
	ageGroup := valueOr(league.AgeGroup, "senior")
	var id int64
	err = db.QueryRow(ctx, `
        INSERT INTO leagues
            (source_provider_id, source_external_id, name, normalized_name, country_code, country_name,
             competition_type, gender, age_group, current_season, provider_refs, coverage)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
        ON CONFLICT (country_code, normalized_name, competition_type, gender, age_group) DO UPDATE SET
            name=EXCLUDED.name,
            current_season=COALESCE(EXCLUDED.current_season, leagues.current_season),
            provider_refs=leagues.provider_refs || EXCLUDED.provider_refs,
            coverage=leagues.coverage || EXCLUDED.coverage,
            updated_at=NOW()
        RETURNING id`, providerID, league.ExternalID, league.Name, normalizeName(league.Name),
		strings.ToUpper(league.CountryCode), league.CountryName, competitionType, gender, ageGroup,
		nullIfEmpty(league.CurrentSeason), providerRefs, coverage).Scan(&id)
	return id, err
}

func (r *Repository) upsertTeam(ctx context.Context, db dbTX, providerID int64, providerCode string, team domain.Team) (int64, error) {
	if team.ExternalID == "" || team.Name == "" {
		return 0, fmt.Errorf("team external ID and name are required")
	}
	providerRefs, _ := json.Marshal(map[string]string{providerCode: team.ExternalID})
	var existingID int64
	err := db.QueryRow(ctx, `
        UPDATE teams SET
			name=$3,
			short_name=COALESCE($4, short_name),
			crest_url=COALESCE($5, crest_url),
			provider_refs=provider_refs || $6,
            updated_at=NOW()
        WHERE source_provider_id=$1 AND source_external_id=$2
		RETURNING id`, providerID, team.ExternalID, team.Name,
		nullIfEmpty(team.ShortName), nullIfEmpty(team.CrestURL), providerRefs).Scan(&existingID)
	if err == nil {
		return existingID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	gender := valueOr(team.Gender, "unknown")
	ageGroup := valueOr(team.AgeGroup, "senior")
	var id int64
	err = db.QueryRow(ctx, `
        INSERT INTO teams
            (source_provider_id, source_external_id, name, normalized_name, short_name, country_code,
             country_name, gender, age_group, crest_url, provider_refs)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
        ON CONFLICT (country_code, normalized_name, gender, age_group) DO UPDATE SET
            name=EXCLUDED.name,
            short_name=COALESCE(EXCLUDED.short_name, teams.short_name),
            crest_url=COALESCE(EXCLUDED.crest_url, teams.crest_url),
            provider_refs=teams.provider_refs || EXCLUDED.provider_refs,
            updated_at=NOW()
        RETURNING id`, providerID, team.ExternalID, team.Name, normalizeName(team.Name), nullIfEmpty(team.ShortName),
		strings.ToUpper(team.CountryCode), team.CountryName, gender, ageGroup, nullIfEmpty(team.CrestURL), providerRefs).Scan(&id)
	return id, err
}

type SaveResult struct {
	Received int
	Saved    int
	Created  int
	Updated  int
	Skipped  int
}

func (r *Repository) SaveFixtures(ctx context.Context, providerCode string, fixtures []domain.Fixture) (SaveResult, error) {
	result := SaveResult{Received: len(fixtures)}
	providerID, err := r.ProviderID(ctx, providerCode)
	if err != nil {
		return result, err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, fixture := range fixtures {
		if err := validateFixture(fixture); err != nil {
			result.Skipped++
			continue
		}
		leagueID, err := r.upsertLeague(ctx, tx, providerID, providerCode, fixture.League)
		if err != nil {
			return result, err
		}
		providerRefs, _ := json.Marshal(map[string]string{providerCode: fixture.ExternalID})
		sum := sha256.Sum256(fixture.Raw)
		checksum := ""
		if len(fixture.Raw) > 0 {
			checksum = hex.EncodeToString(sum[:])
		}
		precision := valueOr(fixture.KickoffPrecision, "time")
		matched, err := mergeMatchingFixture(ctx, tx, leagueID, fixture, providerRefs, checksum, precision)
		if err != nil {
			return result, err
		}
		if matched {
			result.Saved++
			result.Updated++
			continue
		}
		homeID, err := r.upsertTeam(ctx, tx, providerID, providerCode, fixture.Home)
		if err != nil {
			return result, err
		}
		awayID, err := r.upsertTeam(ctx, tx, providerID, providerCode, fixture.Away)
		if err != nil {
			return result, err
		}
		var created bool
		err = tx.QueryRow(ctx, `
            INSERT INTO matches
                (source_provider_id, source_external_id, league_id, season, round, kickoff_at,
                 kickoff_precision, status, home_team_id, away_team_id, home_score, away_score,
                 provider_refs, raw_checksum)
            VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
            ON CONFLICT (league_id, season, home_team_id, away_team_id, kickoff_at) DO UPDATE SET
                status=EXCLUDED.status, home_score=EXCLUDED.home_score, away_score=EXCLUDED.away_score,
                provider_refs=matches.provider_refs || EXCLUDED.provider_refs,
				raw_checksum=COALESCE(EXCLUDED.raw_checksum, matches.raw_checksum), updated_at=NOW()
			RETURNING (xmax = 0)`,
			providerID, fixture.ExternalID, leagueID, fixture.Season, nullIfEmpty(fixture.Round),
			fixture.KickoffAt, precision, fixture.Status, homeID, awayID, fixture.HomeScore,
			fixture.AwayScore, providerRefs, nullIfEmpty(checksum)).Scan(&created)
		if err != nil {
			return result, err
		}
		result.Saved++
		if created {
			result.Created++
		} else {
			result.Updated++
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return result, err
	}
	return result, nil
}

type matchIdentityCandidate struct {
	id            int64
	kickoff       time.Time
	kickoffFormat string
	homeName      string
	homeShortName string
	awayName      string
	awayShortName string
}

func mergeMatchingFixture(
	ctx context.Context,
	tx pgx.Tx,
	leagueID int64,
	fixture domain.Fixture,
	providerRefs []byte,
	checksum string,
	precision string,
) (bool, error) {
	rows, err := tx.Query(ctx, `
		SELECT m.id, m.kickoff_at, m.kickoff_precision,
			h.name, COALESCE(h.short_name, ''), a.name, COALESCE(a.short_name, '')
		FROM matches m
		JOIN teams h ON h.id=m.home_team_id
		JOIN teams a ON a.id=m.away_team_id
		WHERE m.league_id=$1 AND m.season=$2
		  AND m.kickoff_at >= $3 AND m.kickoff_at <= $4`,
		leagueID, fixture.Season, fixture.KickoffAt.Add(-24*time.Hour), fixture.KickoffAt.Add(24*time.Hour))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	matchIDs := make([]int64, 0, 1)
	for rows.Next() {
		var candidate matchIdentityCandidate
		if err := rows.Scan(&candidate.id, &candidate.kickoff, &candidate.kickoffFormat,
			&candidate.homeName, &candidate.homeShortName, &candidate.awayName, &candidate.awayShortName); err != nil {
			return false, err
		}
		if fixtureMatchesCandidate(fixture, candidate) {
			matchIDs = append(matchIDs, candidate.id)
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if len(matchIDs) != 1 {
		return false, nil
	}
	matchID := matchIDs[0]
	_, err = tx.Exec(ctx, `
		UPDATE matches SET
			round=COALESCE($2, round),
			kickoff_at=CASE WHEN kickoff_precision='date' AND $4='time' THEN $3 ELSE kickoff_at END,
			kickoff_precision=CASE WHEN kickoff_precision='date' AND $4='time' THEN 'time' ELSE kickoff_precision END,
			status=CASE WHEN status='finished' AND $5 <> 'finished' THEN status ELSE $5 END,
			home_score=COALESCE($6, home_score),
			away_score=COALESCE($7, away_score),
			provider_refs=provider_refs || $8,
			raw_checksum=COALESCE($9, raw_checksum),
			updated_at=NOW()
		WHERE id=$1`, matchID, nullIfEmpty(fixture.Round), fixture.KickoffAt, precision,
		fixture.Status, fixture.HomeScore, fixture.AwayScore, providerRefs, nullIfEmpty(checksum))
	return err == nil, err
}

func fixtureMatchesCandidate(fixture domain.Fixture, candidate matchIdentityCandidate) bool {
	return teamNamesMatch(fixture.Home.Name, candidate.homeName, candidate.homeShortName) &&
		teamNamesMatch(fixture.Away.Name, candidate.awayName, candidate.awayShortName)
}

func teamNamesMatch(incoming, existing, existingShort string) bool {
	incomingIdentity := footballNameIdentity(incoming)
	if incomingIdentity == "" {
		return false
	}
	for _, candidate := range []string{footballNameIdentity(existing), footballNameIdentity(existingShort)} {
		if incomingIdentity == candidate || strings.HasPrefix(candidate, incomingIdentity+" ") ||
			strings.HasPrefix(incomingIdentity, candidate+" ") {
			return true
		}
	}
	return false
}

func footballNameIdentity(value string) string {
	parts := strings.Fields(normalizeName(value))
	ignored := map[string]bool{
		"ac": true, "afc": true, "cf": true, "fc": true, "sc": true,
	}
	kept := parts[:0]
	for _, part := range parts {
		if !ignored[part] {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " ")
}

func validateFixture(fixture domain.Fixture) error {
	if fixture.ExternalID == "" || fixture.League.ExternalID == "" || fixture.Season == "" || fixture.KickoffAt.IsZero() {
		return fmt.Errorf("fixture identity fields are required")
	}
	if fixture.Home.ExternalID == "" || fixture.Away.ExternalID == "" || fixture.Home.ExternalID == fixture.Away.ExternalID {
		return fmt.Errorf("fixture teams are invalid")
	}
	if (fixture.HomeScore == nil) != (fixture.AwayScore == nil) {
		return fmt.Errorf("scores must both be present or absent")
	}
	return nil
}

type MatchView struct {
	ID               int64     `json:"id"`
	League           string    `json:"league"`
	Country          string    `json:"country"`
	KickoffAt        time.Time `json:"kickoff_at"`
	KickoffPrecision string    `json:"kickoff_precision"`
	Status           string    `json:"status"`
	HomeTeam         string    `json:"home_team"`
	AwayTeam         string    `json:"away_team"`
	HomeScore        *int      `json:"home_score"`
	AwayScore        *int      `json:"away_score"`
}

type EngineMatch struct {
	MatchID          int64     `json:"match_id"`
	LeagueID         int64     `json:"league_id"`
	Season           string    `json:"season"`
	Round            *string   `json:"round"`
	CompetitionType  string    `json:"competition_type"`
	KickoffAt        time.Time `json:"kickoff_at"`
	KickoffPrecision string    `json:"kickoff_precision"`
	Status           string    `json:"status"`
	HomeTeamID       int64     `json:"home_team_id"`
	AwayTeamID       int64     `json:"away_team_id"`
	HomeTeam         string    `json:"home_team"`
	AwayTeam         string    `json:"away_team"`
	HomeScore        *int      `json:"home_score,omitempty"`
	AwayScore        *int      `json:"away_score,omitempty"`
}

type PredictionRequest struct {
	Target      EngineMatch   `json:"target"`
	InputCutoff time.Time     `json:"input_cutoff"`
	History     []EngineMatch `json:"history"`
}

func (r *Repository) PredictionRequest(ctx context.Context, matchID int64, now time.Time) (PredictionRequest, error) {
	var target EngineMatch
	err := r.pool.QueryRow(ctx, `
		SELECT m.id, m.league_id, m.season, m.round, l.competition_type,
			m.kickoff_at, m.kickoff_precision, m.status,
			m.home_team_id, m.away_team_id, h.name, a.name
		FROM matches m
		JOIN leagues l ON l.id=m.league_id
		JOIN teams h ON h.id=m.home_team_id
		JOIN teams a ON a.id=m.away_team_id
		WHERE m.id=$1`, matchID).Scan(&target.MatchID, &target.LeagueID, &target.Season,
		&target.Round, &target.CompetitionType, &target.KickoffAt, &target.KickoffPrecision,
		&target.Status,
		&target.HomeTeamID, &target.AwayTeamID, &target.HomeTeam, &target.AwayTeam)
	if err != nil {
		return PredictionRequest{}, err
	}
	cutoff := now.UTC()
	if !target.KickoffAt.After(cutoff) || (target.Status != "scheduled" && target.Status != "timed") {
		return PredictionRequest{}, ErrPredictionClosed
	}
	rows, err := r.pool.Query(ctx, `
		SELECT m.id, m.league_id, m.season, m.round, l.competition_type,
			m.kickoff_at, m.kickoff_precision, m.status, m.home_team_id, m.away_team_id,
			h.name, a.name, m.home_score, m.away_score
		FROM matches m
		JOIN leagues l ON l.id=m.league_id
		JOIN teams h ON h.id=m.home_team_id
		JOIN teams a ON a.id=m.away_team_id
		WHERE m.league_id=$1 AND m.status='finished'
		  AND m.home_score IS NOT NULL AND m.away_score IS NOT NULL
		  AND m.kickoff_at < $2
		ORDER BY m.kickoff_at, m.id`, target.LeagueID, cutoff)
	if err != nil {
		return PredictionRequest{}, err
	}
	defer rows.Close()
	history := make([]EngineMatch, 0)
	for rows.Next() {
		var match EngineMatch
		if err := rows.Scan(&match.MatchID, &match.LeagueID, &match.Season, &match.Round,
			&match.CompetitionType, &match.KickoffAt, &match.KickoffPrecision, &match.Status,
			&match.HomeTeamID, &match.AwayTeamID, &match.HomeTeam, &match.AwayTeam,
			&match.HomeScore, &match.AwayScore); err != nil {
			return PredictionRequest{}, err
		}
		history = append(history, match)
	}
	if err := rows.Err(); err != nil {
		return PredictionRequest{}, err
	}
	return PredictionRequest{Target: target, InputCutoff: cutoff, History: history}, nil
}

func (r *Repository) FinishedMatches(ctx context.Context) ([]EngineMatch, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT m.id, m.league_id, m.season, m.round, l.competition_type,
			m.kickoff_at, m.kickoff_precision, m.status, m.home_team_id, m.away_team_id,
			h.name, a.name, m.home_score, m.away_score
		FROM matches m
		JOIN leagues l ON l.id=m.league_id
		JOIN teams h ON h.id=m.home_team_id
		JOIN teams a ON a.id=m.away_team_id
		WHERE m.status='finished' AND m.home_score IS NOT NULL AND m.away_score IS NOT NULL
		ORDER BY m.league_id, m.kickoff_at, m.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := make([]EngineMatch, 0)
	for rows.Next() {
		var match EngineMatch
		if err := rows.Scan(&match.MatchID, &match.LeagueID, &match.Season, &match.Round,
			&match.CompetitionType, &match.KickoffAt, &match.KickoffPrecision, &match.Status,
			&match.HomeTeamID, &match.AwayTeamID, &match.HomeTeam, &match.AwayTeam,
			&match.HomeScore, &match.AwayScore); err != nil {
			return nil, err
		}
		matches = append(matches, match)
	}
	return matches, rows.Err()
}

type ModelVersionSpec struct {
	Name               string
	Version            string
	Algorithm          string
	Parameters         map[string]any
	TrainingDataCutoff time.Time
	DatasetFingerprint string
}

func (r *Repository) RegisterModelVersion(ctx context.Context, spec ModelVersionSpec) (int64, error) {
	parameters, err := json.Marshal(spec.Parameters)
	if err != nil {
		return 0, err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE model_versions SET active=FALSE WHERE active AND NOT (name=$1 AND version=$2)`, spec.Name, spec.Version); err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO model_versions
			(name, version, algorithm, parameters, training_data_cutoff, dataset_fingerprint, active)
		VALUES ($1,$2,$3,$4,$5,$6,TRUE)
		ON CONFLICT (name, version) DO UPDATE SET active=TRUE
		RETURNING id`, spec.Name, spec.Version, spec.Algorithm, parameters,
		spec.TrainingDataCutoff, spec.DatasetFingerprint).Scan(&id)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return id, nil
}

type EloRatingRecord struct {
	LeagueID     int64
	TeamID       int64
	MatchID      int64
	RatingBefore float64
	RatingAfter  float64
	AsOf         time.Time
}

func (r *Repository) SavePrediction(
	ctx context.Context,
	matchID int64,
	modelVersionID int64,
	generatedAt time.Time,
	inputCutoff time.Time,
	confidence string,
	dataQuality string,
	generationSource string,
	output json.RawMessage,
	eloHistory []EloRatingRecord,
) (int64, error) {
	if generationSource != "manual" && generationSource != "scheduled" {
		return 0, fmt.Errorf("invalid prediction generation source %q", generationSource)
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, rating := range eloHistory {
		_, err := tx.Exec(ctx, `
			INSERT INTO elo_rating_history
				(model_version_id, league_id, team_id, match_id, rating_before, rating_after, as_of)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			ON CONFLICT (model_version_id, team_id, match_id) DO NOTHING`,
			modelVersionID, rating.LeagueID, rating.TeamID, rating.MatchID,
			rating.RatingBefore, rating.RatingAfter, rating.AsOf)
		if err != nil {
			return 0, err
		}
	}
	var predictionID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO predictions
			(match_id, model_version_id, generated_at, input_data_cutoff,
			 confidence_tier, data_quality_status, generation_source, output)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		RETURNING id`, matchID, modelVersionID, generatedAt, inputCutoff,
		confidence, dataQuality, generationSource, output).Scan(&predictionID)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" &&
			pgErr.ConstraintName == "predictions_scheduled_match_model_idx" {
			return 0, ErrScheduledPredictionExists
		}
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return predictionID, nil
}

var (
	ErrPredictionClosed          = errors.New("prediction is closed after kickoff")
	ErrScheduledPredictionExists = errors.New("scheduled prediction already exists")
)

func (r *Repository) PendingPredictionMatchIDs(
	ctx context.Context,
	start time.Time,
	end time.Time,
	modelName string,
	modelVersion string,
) ([]int64, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT m.id
		FROM matches m
		WHERE m.kickoff_at > $1 AND m.kickoff_at < $2
		  AND m.kickoff_precision='time'
		  AND m.status IN ('scheduled', 'timed')
		  AND NOT EXISTS (
			SELECT 1
			FROM predictions p
			JOIN model_versions mv ON mv.id=p.model_version_id
			WHERE p.match_id=m.id
			  AND p.generation_source='scheduled'
			  AND mv.name=$3 AND mv.version=$4
		  )
		ORDER BY m.kickoff_at, m.id`, start.UTC(), end.UTC(), modelName, modelVersion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

type ForecastRecord struct {
	PredictionID     int64
	MatchID          int64
	League           string
	Country          string
	KickoffAt        time.Time
	KickoffPrecision string
	MatchStatus      string
	HomeTeam         string
	AwayTeam         string
	HomeScore        *int
	AwayScore        *int
	GeneratedAt      time.Time
	InputCutoff      time.Time
	GenerationSource string
	Confidence       string
	DataQuality      string
	ModelName        string
	ModelVersion     string
	Output           json.RawMessage
}

func (r *Repository) ForecastsBetween(
	ctx context.Context, start time.Time, end time.Time,
) ([]ForecastRecord, error) {
	return r.forecastRecords(ctx, `
		SELECT DISTINCT ON (m.id)
			p.id, m.id, l.name, l.country_name, m.kickoff_at, m.kickoff_precision,
			m.status, h.name, a.name, m.home_score, m.away_score,
			p.generated_at, p.input_data_cutoff, p.generation_source,
			p.confidence_tier, p.data_quality_status, mv.name, mv.version, p.output
		FROM matches m
		JOIN leagues l ON l.id=m.league_id
		JOIN teams h ON h.id=m.home_team_id
		JOIN teams a ON a.id=m.away_team_id
		JOIN predictions p ON p.match_id=m.id
		JOIN model_versions mv ON mv.id=p.model_version_id
		WHERE m.kickoff_at >= $1 AND m.kickoff_at < $2
		  AND p.generated_at < m.kickoff_at
		  AND p.input_data_cutoff < m.kickoff_at
		ORDER BY m.id, p.generated_at DESC`, start.UTC(), end.UTC())
}

func (r *Repository) CompletedForecasts(ctx context.Context) ([]ForecastRecord, error) {
	return r.forecastRecords(ctx, `
		SELECT DISTINCT ON (m.id, mv.id)
			p.id, m.id, l.name, l.country_name, m.kickoff_at, m.kickoff_precision,
			m.status, h.name, a.name, m.home_score, m.away_score,
			p.generated_at, p.input_data_cutoff, p.generation_source,
			p.confidence_tier, p.data_quality_status, mv.name, mv.version, p.output
		FROM matches m
		JOIN leagues l ON l.id=m.league_id
		JOIN teams h ON h.id=m.home_team_id
		JOIN teams a ON a.id=m.away_team_id
		JOIN predictions p ON p.match_id=m.id
		JOIN model_versions mv ON mv.id=p.model_version_id
		WHERE m.status='finished'
		  AND m.home_score IS NOT NULL AND m.away_score IS NOT NULL
		  AND p.generated_at < m.kickoff_at
		  AND p.input_data_cutoff < m.kickoff_at
		ORDER BY m.id, mv.id, p.generated_at DESC`)
}

func (r *Repository) forecastRecords(
	ctx context.Context, query string, arguments ...any,
) ([]ForecastRecord, error) {
	rows, err := r.pool.Query(ctx, query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ForecastRecord, 0)
	for rows.Next() {
		var item ForecastRecord
		if err := rows.Scan(
			&item.PredictionID, &item.MatchID, &item.League, &item.Country,
			&item.KickoffAt, &item.KickoffPrecision, &item.MatchStatus,
			&item.HomeTeam, &item.AwayTeam, &item.HomeScore, &item.AwayScore,
			&item.GeneratedAt, &item.InputCutoff, &item.GenerationSource,
			&item.Confidence, &item.DataQuality, &item.ModelName, &item.ModelVersion,
			&item.Output,
		); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *Repository) SaveEvaluation(
	ctx context.Context,
	modelVersionID int64,
	holdoutStrategy string,
	evaluatedMatches int,
	metrics map[string]map[string]float64,
	details json.RawMessage,
) error {
	metricsJSON, err := json.Marshal(metrics)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `
		INSERT INTO model_evaluations
			(model_version_id, holdout_strategy, evaluated_matches, metrics, details)
		VALUES ($1,$2,$3,$4,$5)`, modelVersionID, holdoutStrategy, evaluatedMatches,
		metricsJSON, details)
	return err
}

func (r *Repository) MatchesBetween(ctx context.Context, start, end time.Time) ([]MatchView, error) {
	rows, err := r.pool.Query(ctx, `
        SELECT m.id, l.name, l.country_name, m.kickoff_at, m.kickoff_precision, m.status,
               h.name, a.name, m.home_score, m.away_score
        FROM matches m
        JOIN leagues l ON l.id=m.league_id
        JOIN teams h ON h.id=m.home_team_id
        JOIN teams a ON a.id=m.away_team_id
        WHERE m.kickoff_at >= $1 AND m.kickoff_at < $2
        ORDER BY l.country_name, l.name, m.kickoff_at, h.name`, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]MatchView, 0)
	for rows.Next() {
		var item MatchView
		if err := rows.Scan(&item.ID, &item.League, &item.Country, &item.KickoffAt,
			&item.KickoffPrecision, &item.Status, &item.HomeTeam, &item.AwayTeam,
			&item.HomeScore, &item.AwayScore); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

type CoverageView struct {
	League         string          `json:"league"`
	Country        string          `json:"country"`
	CurrentSeason  *string         `json:"current_season,omitempty"`
	Coverage       json.RawMessage `json:"coverage"`
	SeasonCoverage json.RawMessage `json:"season_coverage"`
	MatchCount     int64           `json:"match_count"`
	FirstMatch     *time.Time      `json:"first_match,omitempty"`
	LastMatch      *time.Time      `json:"last_match,omitempty"`
}

func (r *Repository) Coverage(ctx context.Context) ([]CoverageView, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT l.name, l.country_name, l.current_season, l.coverage,
			COALESCE((
				SELECT jsonb_agg(jsonb_build_object(
					'provider', dp.code,
					'season', sc.season,
					'status', sc.access_status,
					'match_count', sc.match_count,
					'checked_at', sc.checked_at,
					'error', sc.error_message
				) ORDER BY sc.season DESC, dp.code)
				FROM league_season_coverage sc
				JOIN data_providers dp ON dp.id=sc.provider_id
				WHERE sc.league_id=l.id
			), '[]'::jsonb),
               COUNT(m.id), MIN(m.kickoff_at), MAX(m.kickoff_at)
        FROM leagues l LEFT JOIN matches m ON m.league_id=l.id
        GROUP BY l.id ORDER BY l.country_name, l.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]CoverageView, 0)
	for rows.Next() {
		var item CoverageView
		if err := rows.Scan(&item.League, &item.Country, &item.CurrentSeason, &item.Coverage, &item.SeasonCoverage,
			&item.MatchCount, &item.FirstMatch, &item.LastMatch); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *Repository) RecordSeasonCoverage(
	ctx context.Context,
	providerCode string,
	leagueExternalID string,
	season string,
	status string,
	matchCount int,
	message string,
) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO league_season_coverage
			(league_id, provider_id, season, access_status, match_count, error_message, checked_at)
		SELECT l.id, dp.id, $3, $4, $5, $6, NOW()
		FROM leagues l
		CROSS JOIN data_providers dp
		WHERE dp.code=$1 AND l.provider_refs ->> $1=$2
		ON CONFLICT (league_id, provider_id, season) DO UPDATE SET
			access_status=EXCLUDED.access_status,
			match_count=EXCLUDED.match_count,
			error_message=EXCLUDED.error_message,
			checked_at=EXCLUDED.checked_at`,
		providerCode, leagueExternalID, season, status, matchCount, nullIfEmpty(message))
	return err
}

type ProviderStatus struct {
	Code           string     `json:"code"`
	Name           string     `json:"name"`
	Enabled        bool       `json:"enabled"`
	Health         string     `json:"health"`
	QuotaRemaining *int       `json:"quota_remaining,omitempty"`
	QuotaResetAt   *time.Time `json:"quota_reset_at,omitempty"`
	LastSuccessAt  *time.Time `json:"last_success_at,omitempty"`
	LastError      *string    `json:"last_error,omitempty"`
}

func (r *Repository) ProviderStatuses(ctx context.Context) ([]ProviderStatus, error) {
	rows, err := r.pool.Query(ctx, `SELECT code,name,enabled,health_status,quota_remaining,quota_reset_at,last_success_at,last_error
        FROM data_providers ORDER BY priority, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ProviderStatus, 0)
	for rows.Next() {
		var item ProviderStatus
		if err := rows.Scan(&item.Code, &item.Name, &item.Enabled, &item.Health, &item.QuotaRemaining,
			&item.QuotaResetAt, &item.LastSuccessAt, &item.LastError); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *Repository) SetProviderHealth(ctx context.Context, code string, healthy bool, message string) error {
	if healthy {
		_, err := r.pool.Exec(ctx, `UPDATE data_providers SET health_status='healthy', last_success_at=NOW(),
            consecutive_failures=0, last_error=NULL, updated_at=NOW() WHERE code=$1`, code)
		return err
	}
	_, err := r.pool.Exec(ctx, `UPDATE data_providers SET health_status=CASE WHEN consecutive_failures >= 2 THEN 'unavailable' ELSE 'degraded' END,
        last_failure_at=NOW(), consecutive_failures=consecutive_failures+1, last_error=$2, updated_at=NOW() WHERE code=$1`, code, message)
	return err
}

func (r *Repository) WithSchedulerLock(ctx context.Context, fn func(context.Context) error) (bool, error) {
	connection, err := r.pool.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer connection.Release()
	var acquired bool
	if err := connection.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtext('betpredictor-scheduler'))").Scan(&acquired); err != nil {
		return false, err
	}
	if !acquired {
		return false, nil
	}
	defer func() {
		_, _ = connection.Exec(context.Background(), "SELECT pg_advisory_unlock(hashtext('betpredictor-scheduler'))")
	}()
	return true, fn(ctx)
}

func (r *Repository) BeginSync(ctx context.Context, code, operation, scope string) (int64, error) {
	var id int64
	err := r.pool.QueryRow(ctx, `INSERT INTO provider_sync_logs(provider_id,operation,scope,status)
        SELECT id,$2,$3,'running' FROM data_providers WHERE code=$1 RETURNING id`, code, operation, nullIfEmpty(scope)).Scan(&id)
	return id, err
}

func (r *Repository) FinishSync(ctx context.Context, id int64, status string, requests int, result SaveResult, syncErr error) error {
	var message any
	if syncErr != nil {
		message = syncErr.Error()
	}
	missingFields, _ := json.Marshal(map[string]int{"invalid_fixture": result.Skipped})
	_, err := r.pool.Exec(ctx, `UPDATE provider_sync_logs SET status=$2,finished_at=NOW(),request_count=$3,
		records_received=$4,records_created=$5,records_updated=$6,records_skipped=$7,error_message=$8,missing_fields=$9 WHERE id=$1`,
		id, status, requests, result.Received, result.Created, result.Updated, result.Skipped, message, missingFields)
	return err
}

func normalizeName(value string) string {
	var builder strings.Builder
	space := false
	for _, char := range strings.ToLower(strings.TrimSpace(value)) {
		if unicode.IsLetter(char) || unicode.IsDigit(char) {
			builder.WriteRune(char)
			space = false
		} else if !space && builder.Len() > 0 {
			builder.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(builder.String())
}

func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func nullIfEmpty(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}
