package domain

import (
	"context"
	"time"
)

type League struct {
	ExternalID    string
	Name          string
	CountryCode   string
	CountryName   string
	Type          string
	Gender        string
	AgeGroup      string
	CurrentSeason string
	Coverage      map[string]bool
}

type Team struct {
	ExternalID  string
	Name        string
	ShortName   string
	CountryCode string
	CountryName string
	Gender      string
	AgeGroup    string
	CrestURL    string
}

type Fixture struct {
	ExternalID       string
	League           League
	Season           string
	Round            string
	KickoffAt        time.Time
	KickoffPrecision string
	Status           string
	Home             Team
	Away             Team
	HomeScore        *int
	AwayScore        *int
	Raw              []byte
}

type Result = Fixture

type Quota struct {
	Limit     *int       `json:"limit,omitempty"`
	Remaining *int       `json:"remaining,omitempty"`
	ResetAt   *time.Time `json:"reset_at,omitempty"`
}

type Provider interface {
	Code() string
	Name() string
	GetLeagues(ctx context.Context) ([]League, error)
	GetFixtures(ctx context.Context, date time.Time) ([]Fixture, error)
	GetResults(ctx context.Context, leagueID, season string) ([]Result, error)
	GetTeams(ctx context.Context, leagueID, season string) ([]Team, error)
	Quota() Quota
}
