package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"betpredictor/backend/internal/config"
	"betpredictor/backend/internal/domain"
	"betpredictor/backend/internal/forecast"
	"betpredictor/backend/internal/httpapi"
	"betpredictor/backend/internal/predictionengine"
	"betpredictor/backend/internal/providers/apifootball"
	"betpredictor/backend/internal/providers/csvimport"
	"betpredictor/backend/internal/providers/footballdata"
	"betpredictor/backend/internal/providers/httpclient"
	"betpredictor/backend/internal/repository"
	"betpredictor/backend/internal/service"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(context.Background(), os.Args[1:], logger); err != nil {
		logger.Error("command failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	command := "serve"
	if len(args) > 0 {
		command = args[0]
		args = args[1:]
	}
	repo, err := repository.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer repo.Close()

	if command == "migrate" {
		return repo.Migrate(ctx, cfg.MigrationsDir)
	}
	if err := initializeProviderRows(ctx, repo, cfg); err != nil {
		return err
	}
	providers, err := configuredProviders(ctx, repo, cfg)
	if err != nil {
		return err
	}

	switch command {
	case "serve":
		return serve(ctx, repo, cfg, providers, logger)
	case "sync":
		return service.NewSyncer(repo, providers, cfg.FixtureDaysAhead, logger).SyncAll(ctx)
	case "provider-probe":
		return providerProbe(ctx, providers)
	case "provider-window-report":
		return providerWindowReport(ctx, repo, providers, args)
	case "backfill-results":
		return backfillResults(ctx, repo, providers, args)
	case "evaluate-models":
		return evaluateModels(ctx, repo, cfg.EngineURL)
	case "generate-predictions":
		return generatePredictions(ctx, repo, cfg)
	case "import-csv":
		return importCSV(ctx, repo, cfg, args)
	default:
		return fmt.Errorf("unknown command %q; use serve, migrate, sync, provider-probe, provider-window-report, backfill-results, evaluate-models, generate-predictions, or import-csv", command)
	}
}

func initializeProviderRows(ctx context.Context, repo *repository.Repository, cfg config.Config) error {
	ten := 10
	hundred := cfg.APIFootballDailyLimit
	specs := []repository.ProviderSpec{
		{Code: "football-data", Name: "football-data.org", Type: "api", BaseURL: cfg.FootballDataBaseURL,
			Enabled: cfg.FootballDataAPIKey != "", Priority: 10, RateLimitPerMinute: &ten},
		{Code: "api-football", Name: "API-Football", Type: "api", BaseURL: cfg.APIFootballBaseURL,
			Enabled: cfg.APIFootballAPIKey != "", Priority: 20, RateLimitPerMinute: &ten, DailyLimit: &hundred},
		{Code: "csv", Name: "CSV import", Type: "csv", Enabled: true, Priority: 100},
	}
	for _, spec := range specs {
		if err := repo.UpsertProvider(ctx, spec); err != nil {
			return err
		}
	}
	return repo.SetProviderHealth(ctx, "csv", true, "")
}

func configuredProviders(ctx context.Context, repo *repository.Repository, cfg config.Config) ([]domain.Provider, error) {
	providers := make([]domain.Provider, 0, 2)
	if cfg.FootballDataAPIKey != "" {
		budget := repository.NewProviderBudget(repo, "football-data", 0)
		if err := budget.Load(ctx); err != nil {
			return nil, err
		}
		providers = append(providers, footballdata.New(cfg.FootballDataBaseURL, cfg.FootballDataAPIKey, budget, budget.Snapshot))
	}
	if cfg.APIFootballAPIKey != "" {
		budget := repository.NewProviderBudget(repo, "api-football", cfg.APIFootballDailyLimit)
		if err := budget.Load(ctx); err != nil {
			return nil, err
		}
		providers = append(providers, apifootball.New(cfg.APIFootballBaseURL, cfg.APIFootballAPIKey, budget, budget.Snapshot))
	}
	return providers, nil
}

func serve(ctx context.Context, repo *repository.Repository, cfg config.Config, providers []domain.Provider, logger *slog.Logger) error {
	frontend, err := httpapi.Frontend(cfg.FrontendDir)
	if err != nil {
		return err
	}
	engineClient := predictionengine.New(cfg.EngineURL)
	forecaster := forecast.New(repo, engineClient)
	api, err := httpapi.New(
		repo, cfg.Timezone, len(providers), frontend, logger,
		forecaster,
	)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	serviceContext, cancel := context.WithCancel(ctx)
	defer cancel()
	go service.NewScheduler(
		service.NewSyncer(repo, providers, cfg.FixtureDaysAhead, logger),
		forecaster,
		cfg.PredictionDaysAhead,
		cfg.SyncInterval,
		logger,
	).Run(serviceContext)

	shutdownContext, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-shutdownContext.Done()
		cancel()
		deadline, deadlineCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer deadlineCancel()
		_ = server.Shutdown(deadline)
	}()
	logger.Info("server starting", "address", cfg.HTTPAddr, "live_providers", len(providers))
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func generatePredictions(
	ctx context.Context, repo *repository.Repository, cfg config.Config,
) error {
	start := time.Now().UTC()
	end := start.AddDate(0, 0, cfg.PredictionDaysAhead)
	result, err := forecast.New(
		repo, predictionengine.New(cfg.EngineURL),
	).GenerateWindow(ctx, start, end)
	if err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(encoded))
	if result.Failed > 0 {
		return fmt.Errorf("%d predictions failed", result.Failed)
	}
	return nil
}

func providerProbe(ctx context.Context, providers []domain.Provider) error {
	if len(providers) == 0 {
		fmt.Println("No live provider configured. Set FOOTBALL_DATA_API_KEY and/or API_FOOTBALL_API_KEY.")
		return nil
	}
	results := service.Probe(ctx, providers, time.Now().UTC())
	for _, result := range results {
		fmt.Printf("Provider: %s (%s)\n", result.Name, result.Code)
		if result.Error != "" {
			fmt.Printf("  Error: %s\n", result.Error)
		}
		fmt.Printf("  Leagues returned: %d\n", result.LeagueCount)
		fmt.Printf("  Current seasons available: %t (%d leagues)\n", result.CurrentSeasonAvailable, result.CurrentSeasonCount)
		fmt.Printf("  Today's fixtures returned: %d\n", result.TodayFixtureCount)
		if len(result.Leagues) > 0 {
			fmt.Printf("  Leagues: %s\n", strings.Join(result.Leagues, ", "))
		}
		if result.Quota.Remaining != nil {
			fmt.Printf("  Remaining quota: %d\n", *result.Quota.Remaining)
		} else {
			fmt.Println("  Remaining quota: not reported by provider")
		}
		if result.Quota.ResetAt != nil {
			fmt.Printf("  Quota reset: %s\n", result.Quota.ResetAt.Format(time.RFC3339))
		}
	}
	return nil
}

type fixtureRangeProvider interface {
	GetFixturesRange(context.Context, time.Time, time.Time) ([]domain.Fixture, error)
}

func providerWindowReport(ctx context.Context, repo *repository.Repository, providers []domain.Provider, args []string) error {
	flags := flag.NewFlagSet("provider-window-report", flag.ContinueOnError)
	pastDays := flags.Int("past-days", 21, "number of completed UTC dates before the reference date")
	futureDays := flags.Int("future-days", 21, "number of UTC dates starting at the reference date")
	referenceText := flags.String("reference-date", time.Now().UTC().Format(time.DateOnly), "UTC reference date in YYYY-MM-DD format")
	storePast := flags.Bool("store-past", false, "store matches returned for the past window")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *pastDays < 1 || *pastDays > 90 || *futureDays < 1 || *futureDays > 90 {
		return fmt.Errorf("past-days and future-days must be between 1 and 90")
	}
	reference, err := time.ParseInLocation(time.DateOnly, *referenceText, time.UTC)
	if err != nil {
		return fmt.Errorf("reference-date must use YYYY-MM-DD: %w", err)
	}

	var provider domain.Provider
	var ranged fixtureRangeProvider
	for _, candidate := range providers {
		if candidate.Code() != "football-data" {
			continue
		}
		implementation, ok := candidate.(fixtureRangeProvider)
		if !ok {
			return fmt.Errorf("football-data adapter does not support fixture ranges")
		}
		provider = candidate
		ranged = implementation
		break
	}
	if provider == nil {
		return fmt.Errorf("football-data provider is not configured")
	}

	leagues, err := provider.GetLeagues(ctx)
	if err != nil {
		return fmt.Errorf("list football-data competitions: %w", err)
	}
	names := make([]string, 0, len(leagues))
	for _, league := range leagues {
		names = append(names, league.Name)
	}
	sort.Strings(names)

	pastStart := reference.AddDate(0, 0, -*pastDays)
	pastEnd := reference.AddDate(0, 0, -1)
	futureStart := reference
	futureEnd := reference.AddDate(0, 0, *futureDays-1)

	pastCounts, pastDates, stored, err := collectFixtureWindow(ctx, repo, provider.Code(), ranged, pastStart, pastEnd, *storePast)
	if err != nil {
		return fmt.Errorf("past fixture window: %w", err)
	}
	futureCounts, futureDates, _, err := collectFixtureWindow(ctx, repo, provider.Code(), ranged, futureStart, futureEnd, false)
	if err != nil {
		return fmt.Errorf("future fixture window: %w", err)
	}

	printWindowCounts("Previous window", pastStart, pastEnd, names, pastCounts, pastDates)
	printWindowCounts("Next window", futureStart, futureEnd, names, futureCounts, futureDates)
	if *storePast {
		fmt.Printf("Past matches stored: received=%d saved=%d created=%d updated=%d skipped=%d\n",
			stored.Received, stored.Saved, stored.Created, stored.Updated, stored.Skipped)
	}
	quota := provider.Quota()
	if quota.Remaining != nil {
		fmt.Printf("Remaining quota: %d\n", *quota.Remaining)
	}
	return nil
}

func collectFixtureWindow(
	ctx context.Context,
	repo *repository.Repository,
	providerCode string,
	provider fixtureRangeProvider,
	start time.Time,
	end time.Time,
	store bool,
) (map[string]int, map[string]int, repository.SaveResult, error) {
	counts := make(map[string]int)
	dateCounts := make(map[string]int)
	combined := repository.SaveResult{}
	for chunkStart := start; !chunkStart.After(end); chunkStart = chunkStart.AddDate(0, 0, 10) {
		chunkEnd := chunkStart.AddDate(0, 0, 9)
		if chunkEnd.After(end) {
			chunkEnd = end
		}
		fixtures, err := provider.GetFixturesRange(ctx, chunkStart, chunkEnd)
		if err != nil {
			return nil, nil, combined, err
		}
		for _, fixture := range fixtures {
			counts[fixture.League.Name]++
			dateCounts[fixture.KickoffAt.UTC().Format(time.DateOnly)]++
		}
		if store && len(fixtures) > 0 {
			result, err := repo.SaveFixtures(ctx, providerCode, fixtures)
			if err != nil {
				return nil, nil, combined, err
			}
			combined.Received += result.Received
			combined.Saved += result.Saved
			combined.Created += result.Created
			combined.Updated += result.Updated
			combined.Skipped += result.Skipped
		}
	}
	return counts, dateCounts, combined, nil
}

func printWindowCounts(label string, start, end time.Time, leagueNames []string, counts, dateCounts map[string]int) {
	total := 0
	fmt.Printf("%s (%s to %s):\n", label, start.Format(time.DateOnly), end.Format(time.DateOnly))
	for _, name := range leagueNames {
		count := counts[name]
		total += count
		fmt.Printf("  %s: %d\n", name, count)
	}
	fmt.Printf("  Total: %d\n", total)
	fmt.Println("  Matches by UTC date:")
	for date := start; !date.After(end); date = date.AddDate(0, 0, 1) {
		dateText := date.Format(time.DateOnly)
		fmt.Printf("    %s: %d\n", dateText, dateCounts[dateText])
	}
}

func backfillResults(ctx context.Context, repo *repository.Repository, providers []domain.Provider, args []string) error {
	flags := flag.NewFlagSet("backfill-results", flag.ContinueOnError)
	previousSeasons := flags.Int("previous-seasons", 5, "maximum previous seasons to request after the current season")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *previousSeasons < 0 || *previousSeasons > 10 {
		return fmt.Errorf("previous-seasons must be between 0 and 10")
	}

	for _, provider := range providers {
		if provider.Code() != "football-data" {
			continue
		}
		leagues, err := provider.GetLeagues(ctx)
		if err != nil {
			return fmt.Errorf("list %s competitions: %w", provider.Code(), err)
		}
		if _, err := repo.SaveLeagues(ctx, provider.Code(), leagues); err != nil {
			return err
		}
		for _, league := range leagues {
			currentYear, err := strconv.Atoi(league.CurrentSeason)
			if err != nil {
				if recordErr := repo.RecordSeasonCoverage(ctx, provider.Code(), league.ExternalID,
					league.CurrentSeason, "unavailable", 0, "current season is not a numeric year"); recordErr != nil {
					return recordErr
				}
				continue
			}
			for offset := 0; offset <= *previousSeasons; offset++ {
				season := strconv.Itoa(currentYear - offset)
				results, fetchErr := provider.GetResults(ctx, league.ExternalID, season)
				if fetchErr != nil {
					status, stop := seasonAccessFailure(fetchErr)
					if err := repo.RecordSeasonCoverage(ctx, provider.Code(), league.ExternalID,
						season, status, 0, fetchErr.Error()); err != nil {
						return err
					}
					fmt.Printf("%s %s: %s (%s)\n", league.Name, season, status, fetchErr)
					if stop {
						break
					}
					continue
				}
				saved, err := repo.SaveFixtures(ctx, provider.Code(), results)
				if err != nil {
					return fmt.Errorf("save %s %s: %w", league.Name, season, err)
				}
				if err := repo.RecordSeasonCoverage(ctx, provider.Code(), league.ExternalID,
					season, "accessible", len(results), ""); err != nil {
					return err
				}
				fmt.Printf("%s %s: accessible received=%d created=%d updated=%d skipped=%d\n",
					league.Name, season, len(results), saved.Created, saved.Updated, saved.Skipped)
			}
		}
		return nil
	}
	return fmt.Errorf("football-data provider is not configured")
}

func seasonAccessFailure(err error) (string, bool) {
	var statusErr *httpclient.StatusError
	if errors.As(err, &statusErr) {
		switch statusErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "refused", true
		case http.StatusNotFound:
			return "unavailable", false
		}
	}
	return "unavailable", false
}

func evaluateModels(ctx context.Context, repo *repository.Repository, engineURL string) error {
	matches, err := repo.FinishedMatches(ctx)
	if err != nil {
		return err
	}
	if len(matches) == 0 {
		return fmt.Errorf("no finished matches are available for evaluation")
	}
	result, err := predictionengine.New(engineURL).Evaluate(ctx, map[string]any{
		"matches": matches, "holdout_fraction": 0.2,
	})
	if err != nil {
		return err
	}
	cutoff := matches[0].KickoffAt
	for _, match := range matches[1:] {
		if match.KickoffAt.After(cutoff) {
			cutoff = match.KickoffAt
		}
	}
	modelVersionID, err := repo.RegisterModelVersion(ctx, repository.ModelVersionSpec{
		Name: result.Model.Name, Version: result.Model.Version, Algorithm: result.Model.Algorithm,
		Parameters: result.Model.Parameters, TrainingDataCutoff: cutoff,
		DatasetFingerprint: result.Model.DatasetFingerprint,
	})
	if err != nil {
		return err
	}
	if err := repo.SaveEvaluation(ctx, modelVersionID, result.HoldoutStrategy,
		result.EvaluatedMatches, result.Metrics, result.Raw); err != nil {
		return err
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, result.Raw, "", "  "); err != nil {
		return err
	}
	fmt.Println(formatted.String())
	return nil
}

func importCSV(ctx context.Context, repo *repository.Repository, cfg config.Config, args []string) error {
	flags := flag.NewFlagSet("import-csv", flag.ContinueOnError)
	file := flags.String("file", "", "CSV file path")
	league := flags.String("league", "", "canonical league name")
	leagueCode := flags.String("league-code", "", "optional stable league code")
	country := flags.String("country", "", "country name")
	countryCode := flags.String("country-code", "", "ISO-style country code")
	season := flags.String("season", "", "season label")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	location, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return err
	}
	provider, err := csvimport.Load(csvimport.Options{
		File: *file, LeagueName: *league, LeagueCode: *leagueCode,
		CountryName: *country, CountryCode: *countryCode, Season: *season, Location: location,
	})
	if err != nil {
		return err
	}
	leagues, _ := provider.GetLeagues(ctx)
	if _, err := repo.SaveLeagues(ctx, provider.Code(), leagues); err != nil {
		return err
	}
	result, err := repo.SaveFixtures(ctx, provider.Code(), provider.AllFixtures())
	if err != nil {
		return err
	}
	fmt.Printf("Created %d matches; updated %d existing matches; skipped %d invalid rows.\n", result.Created, result.Updated, result.Skipped)
	return nil
}
