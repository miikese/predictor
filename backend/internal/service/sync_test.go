package service

import (
	"context"
	"testing"
	"time"

	"betpredictor/backend/internal/domain"
)

type probeProvider struct {
	leagueCalls  int
	fixtureCalls int
}

func (p *probeProvider) Code() string        { return "probe" }
func (p *probeProvider) Name() string        { return "Probe" }
func (p *probeProvider) Quota() domain.Quota { return domain.Quota{} }
func (p *probeProvider) GetLeagues(context.Context) ([]domain.League, error) {
	p.leagueCalls++
	return []domain.League{{Name: "League", CurrentSeason: "2026"}}, nil
}
func (p *probeProvider) GetFixtures(context.Context, time.Time) ([]domain.Fixture, error) {
	p.fixtureCalls++
	return []domain.Fixture{{ExternalID: "1"}}, nil
}
func (p *probeProvider) GetResults(context.Context, string, string) ([]domain.Result, error) {
	return nil, nil
}
func (p *probeProvider) GetTeams(context.Context, string, string) ([]domain.Team, error) {
	return nil, nil
}

func TestProbeUsesTwoCalls(t *testing.T) {
	provider := &probeProvider{}
	results := Probe(context.Background(), []domain.Provider{provider}, time.Now())
	if provider.leagueCalls != 1 || provider.fixtureCalls != 1 {
		t.Fatalf("expected minimum two calls, got leagues=%d fixtures=%d", provider.leagueCalls, provider.fixtureCalls)
	}
	if len(results) != 1 || !results[0].CurrentSeasonAvailable || results[0].TodayFixtureCount != 1 {
		t.Fatalf("unexpected probe result: %#v", results)
	}
}
