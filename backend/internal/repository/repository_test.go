package repository

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"betpredictor/backend/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type sourceIdentityDB struct {
	queries []string
	id      int64
}

func TestFixtureIdentityMatchesProviderShortNamesAcrossDatePrecision(t *testing.T) {
	fixture := domain.Fixture{
		Season:    "2026",
		KickoffAt: time.Date(2026, time.November, 8, 14, 0, 0, 0, time.UTC),
		Home:      domain.Team{Name: "Brighton"},
		Away:      domain.Team{Name: "Brentford"},
	}
	candidate := matchIdentityCandidate{
		kickoff:       time.Date(2026, time.November, 8, 0, 0, 0, 0, time.UTC),
		kickoffFormat: "date",
		homeName:      "Brighton & Hove Albion FC",
		homeShortName: "Brighton Hove",
		awayName:      "Brentford FC",
		awayShortName: "Brentford",
	}
	if !fixtureMatchesCandidate(fixture, candidate) {
		t.Fatal("expected provider short names to reconcile the CSV fixture")
	}
}

func TestFootballNameIdentityRemovesClubSuffixes(t *testing.T) {
	if got := footballNameIdentity("Liverpool FC"); got != "liverpool" {
		t.Fatalf("unexpected identity: %q", got)
	}
}

func (db *sourceIdentityDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, fmt.Errorf("unexpected Exec call")
}

func (db *sourceIdentityDB) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	db.queries = append(db.queries, query)
	return sourceIdentityRow{id: db.id}
}

type sourceIdentityRow struct {
	id int64
}

func (row sourceIdentityRow) Scan(destinations ...any) error {
	if len(destinations) != 1 {
		return fmt.Errorf("expected one scan destination")
	}
	id, ok := destinations[0].(*int64)
	if !ok {
		return fmt.Errorf("expected int64 scan destination")
	}
	*id = row.id
	return nil
}

func TestUpsertLeagueReconcilesExistingProviderIdentityBeforeInsert(t *testing.T) {
	db := &sourceIdentityDB{id: 42}
	repo := &Repository{}
	league := domain.League{
		ExternalID: "WC",
		Name:       "FIFA World Cup",
		Coverage:   map[string]bool{"fixtures": true},
	}

	id, err := repo.upsertLeague(context.Background(), db, 1, "football-data", league)
	if err != nil {
		t.Fatal(err)
	}
	if id != 42 {
		t.Fatalf("expected existing league ID 42, got %d", id)
	}
	if len(db.queries) != 1 {
		t.Fatalf("expected source identity update to avoid an insert, got %d queries", len(db.queries))
	}
	if !strings.Contains(db.queries[0], "WHERE source_provider_id=$1 AND source_external_id=$2") {
		t.Fatalf("expected provider identity lookup, got query %q", db.queries[0])
	}
}
