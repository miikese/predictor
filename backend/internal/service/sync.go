package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"betpredictor/backend/internal/domain"
	"betpredictor/backend/internal/forecast"
	"betpredictor/backend/internal/repository"
)

type Syncer struct {
	repo      *repository.Repository
	providers []domain.Provider
	daysAhead int
	logger    *slog.Logger
}

func NewSyncer(repo *repository.Repository, providers []domain.Provider, daysAhead int, logger *slog.Logger) *Syncer {
	return &Syncer{repo: repo, providers: providers, daysAhead: daysAhead, logger: logger}
}

func (s *Syncer) SyncAll(ctx context.Context) error {
	if len(s.providers) == 0 {
		s.logger.Info("fixture sync skipped", "reason", "no live provider configured")
		return nil
	}
	_, err := s.repo.WithSchedulerLock(ctx, func(lockContext context.Context) error {
		for _, provider := range s.providers {
			if err := s.syncProvider(lockContext, provider); err != nil {
				s.logger.Error("provider sync failed", "provider", provider.Code(), "error", err)
			}
		}
		return nil
	})
	return err
}

func (s *Syncer) syncProvider(ctx context.Context, provider domain.Provider) error {
	logID, err := s.repo.BeginSync(ctx, provider.Code(), "fixtures", fmt.Sprintf("today+%dd", s.daysAhead))
	if err != nil {
		return err
	}
	requests := 0
	combined := repository.SaveResult{}
	leagues, err := provider.GetLeagues(ctx)
	requests++
	if err != nil {
		_ = s.repo.FinishSync(ctx, logID, "failed", requests, combined, err)
		_ = s.repo.SetProviderHealth(ctx, provider.Code(), false, err.Error())
		return err
	}
	if _, err := s.repo.SaveLeagues(ctx, provider.Code(), leagues); err != nil {
		_ = s.repo.FinishSync(ctx, logID, "failed", requests, combined, err)
		return err
	}
	now := time.Now().UTC()
	for offset := 0; offset <= s.daysAhead; offset++ {
		fixtures, fixtureErr := provider.GetFixtures(ctx, now.AddDate(0, 0, offset))
		requests++
		if fixtureErr != nil {
			_ = s.repo.FinishSync(ctx, logID, "partial", requests, combined, fixtureErr)
			_ = s.repo.SetProviderHealth(ctx, provider.Code(), false, fixtureErr.Error())
			return fixtureErr
		}
		result, saveErr := s.repo.SaveFixtures(ctx, provider.Code(), fixtures)
		if saveErr != nil {
			_ = s.repo.FinishSync(ctx, logID, "partial", requests, combined, saveErr)
			return saveErr
		}
		combined.Received += result.Received
		combined.Saved += result.Saved
		combined.Created += result.Created
		combined.Updated += result.Updated
		combined.Skipped += result.Skipped
	}
	_ = s.repo.FinishSync(ctx, logID, "success", requests, combined, nil)
	_ = s.repo.SetProviderHealth(ctx, provider.Code(), true, "")
	s.logger.Info("provider sync complete", "provider", provider.Code(), "created", combined.Created, "updated", combined.Updated)
	return nil
}

type ProbeResult struct {
	Code                   string       `json:"code"`
	Name                   string       `json:"name"`
	LeagueCount            int          `json:"league_count"`
	Leagues                []string     `json:"leagues"`
	CurrentSeasonCount     int          `json:"current_season_count"`
	TodayFixtureCount      int          `json:"today_fixture_count"`
	CurrentSeasonAvailable bool         `json:"current_season_available"`
	Quota                  domain.Quota `json:"quota"`
	Error                  string       `json:"error,omitempty"`
}

func Probe(ctx context.Context, providers []domain.Provider, today time.Time) []ProbeResult {
	results := make([]ProbeResult, 0, len(providers))
	for _, provider := range providers {
		result := ProbeResult{Code: provider.Code(), Name: provider.Name()}
		leagues, err := provider.GetLeagues(ctx)
		if err != nil {
			result.Error = err.Error()
			result.Quota = provider.Quota()
			results = append(results, result)
			continue
		}
		result.LeagueCount = len(leagues)
		result.Leagues = make([]string, 0, len(leagues))
		for _, league := range leagues {
			result.Leagues = append(result.Leagues, league.Name)
			if league.CurrentSeason != "" {
				result.CurrentSeasonCount++
			}
		}
		fixtures, fixtureErr := provider.GetFixtures(ctx, today)
		if fixtureErr != nil {
			result.Error = fixtureErr.Error()
		} else {
			result.TodayFixtureCount = len(fixtures)
			result.CurrentSeasonAvailable = result.CurrentSeasonCount > 0
		}
		result.Quota = provider.Quota()
		results = append(results, result)
	}
	return results
}

type Scheduler struct {
	syncer              *Syncer
	forecaster          forecastWindowGenerator
	predictionDaysAhead int
	interval            time.Duration
	logger              *slog.Logger
}

type forecastWindowGenerator interface {
	GenerateWindow(context.Context, time.Time, time.Time) (forecast.WindowResult, error)
}

func NewScheduler(
	syncer *Syncer,
	forecaster forecastWindowGenerator,
	predictionDaysAhead int,
	interval time.Duration,
	logger *slog.Logger,
) *Scheduler {
	return &Scheduler{
		syncer: syncer, forecaster: forecaster, predictionDaysAhead: predictionDaysAhead,
		interval: interval, logger: logger,
	}
}

func (s *Scheduler) Run(ctx context.Context) {
	s.runCycle(ctx, "initial")
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runCycle(ctx, "scheduled")
		}
	}
}

func (s *Scheduler) runCycle(ctx context.Context, kind string) {
	if err := s.syncer.SyncAll(ctx); err != nil {
		s.logger.Error(kind+" sync failed", "error", err)
	}
	if s.forecaster == nil {
		return
	}
	start := time.Now().UTC()
	end := start.AddDate(0, 0, s.predictionDaysAhead)
	result, err := s.forecaster.GenerateWindow(ctx, start, end)
	if err != nil {
		s.logger.Error(kind+" forecast generation failed", "error", err)
		return
	}
	s.logger.Info(
		kind+" forecast generation complete",
		"candidates", result.Candidates,
		"created", result.Created,
		"skipped", result.Skipped,
		"failed", result.Failed,
	)
}
