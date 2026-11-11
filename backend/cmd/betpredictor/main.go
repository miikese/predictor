package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"betpredictor/backend/internal/config"
	"betpredictor/backend/internal/domain"
	"betpredictor/backend/internal/httpapi"
	"betpredictor/backend/internal/providers/apifootball"
	"betpredictor/backend/internal/providers/csvimport"
	"betpredictor/backend/internal/providers/footballdata"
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
	case "import-csv":
		return importCSV(ctx, repo, cfg, args)
	default:
		return fmt.Errorf("unknown command %q; use serve, migrate, sync, provider-probe, or import-csv", command)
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
	api, err := httpapi.New(repo, cfg.Timezone, len(providers), frontend, logger)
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
