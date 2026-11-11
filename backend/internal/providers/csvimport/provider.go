package csvimport

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"betpredictor/backend/internal/domain"
)

type Options struct {
	File        string
	LeagueName  string
	LeagueCode  string
	CountryCode string
	CountryName string
	Season      string
	Location    *time.Location
}

type Provider struct {
	league   domain.League
	fixtures []domain.Fixture
	teams    []domain.Team
}

func Load(options Options) (*Provider, error) {
	if options.File == "" || options.LeagueName == "" || options.Season == "" {
		return nil, fmt.Errorf("file, league name, and season are required")
	}
	if options.Location == nil {
		options.Location = time.UTC
	}
	file, err := os.Open(options.File)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	reader := csv.NewReader(file)
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = -1
	headers, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("read CSV header: %w", err)
	}
	columns := make(map[string]int, len(headers))
	for index, header := range headers {
		columns[normalizeHeader(header)] = index
	}
	if !hasAny(columns, "hometeam", "team1", "home") || !hasAny(columns, "awayteam", "team2", "away") || !hasAny(columns, "date", "matchdate") {
		return nil, fmt.Errorf("unsupported CSV: date, home team, and away team columns are required")
	}

	leagueCode := options.LeagueCode
	if leagueCode == "" {
		leagueCode = slug(options.CountryCode + "-" + options.LeagueName)
	}
	league := domain.League{
		ExternalID: leagueCode, Name: options.LeagueName,
		CountryCode: strings.ToUpper(options.CountryCode), CountryName: options.CountryName,
		Type: "league", Gender: "unknown", AgeGroup: "senior", CurrentSeason: options.Season,
		Coverage: map[string]bool{
			"historical_results": true, "fixtures": true, "live": false,
		},
	}

	var fixtures []domain.Fixture
	teamMap := make(map[string]domain.Team)
	for rowNumber := 2; ; rowNumber++ {
		row, readErr := reader.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("row %d: %w", rowNumber, readErr)
		}
		homeName := value(row, columns, "hometeam", "team1", "home")
		awayName := value(row, columns, "awayteam", "team2", "away")
		if homeName == "" || awayName == "" || strings.EqualFold(homeName, awayName) {
			return nil, fmt.Errorf("row %d: invalid teams", rowNumber)
		}
		kickoff, precision, parseErr := parseKickoff(value(row, columns, "date", "matchdate"), value(row, columns, "time", "kickoff"), options.Location)
		if parseErr != nil {
			return nil, fmt.Errorf("row %d: %w", rowNumber, parseErr)
		}
		homeScore, awayScore, scoreErr := parseScore(row, columns)
		if scoreErr != nil {
			return nil, fmt.Errorf("row %d: %w", rowNumber, scoreErr)
		}
		home := csvTeam(homeName, options)
		away := csvTeam(awayName, options)
		teamMap[home.ExternalID] = home
		teamMap[away.ExternalID] = away
		status := "scheduled"
		if homeScore != nil {
			status = "finished"
		}
		identity := strings.Join([]string{leagueCode, options.Season, kickoff.Format(time.RFC3339), home.ExternalID, away.ExternalID}, "|")
		sum := sha256.Sum256([]byte(identity))
		fixtures = append(fixtures, domain.Fixture{
			ExternalID: hex.EncodeToString(sum[:16]), League: league, Season: options.Season,
			Round: value(row, columns, "round", "matchday"), KickoffAt: kickoff,
			KickoffPrecision: precision, Status: status, Home: home, Away: away,
			HomeScore: homeScore, AwayScore: awayScore,
		})
	}
	teams := make([]domain.Team, 0, len(teamMap))
	for _, team := range teamMap {
		teams = append(teams, team)
	}
	sort.Slice(teams, func(i, j int) bool { return teams[i].Name < teams[j].Name })
	return &Provider{league: league, fixtures: fixtures, teams: teams}, nil
}

func (p *Provider) Code() string        { return "csv" }
func (p *Provider) Name() string        { return "CSV import" }
func (p *Provider) Quota() domain.Quota { return domain.Quota{} }

func (p *Provider) GetLeagues(context.Context) ([]domain.League, error) {
	return []domain.League{p.league}, nil
}

func (p *Provider) GetFixtures(_ context.Context, date time.Time) ([]domain.Fixture, error) {
	fixtures := make([]domain.Fixture, 0)
	for _, fixture := range p.fixtures {
		if fixture.KickoffAt.Format(time.DateOnly) == date.Format(time.DateOnly) {
			fixtures = append(fixtures, fixture)
		}
	}
	return fixtures, nil
}

func (p *Provider) GetResults(context.Context, string, string) ([]domain.Result, error) {
	results := make([]domain.Result, 0, len(p.fixtures))
	for _, fixture := range p.fixtures {
		if fixture.Status == "finished" {
			results = append(results, fixture)
		}
	}
	return results, nil
}

func (p *Provider) GetTeams(context.Context, string, string) ([]domain.Team, error) {
	return append([]domain.Team(nil), p.teams...), nil
}

func (p *Provider) AllFixtures() []domain.Fixture {
	return append([]domain.Fixture(nil), p.fixtures...)
}

func csvTeam(name string, options Options) domain.Team {
	return domain.Team{
		ExternalID: slug(options.CountryCode + "-" + name), Name: strings.TrimSpace(name),
		CountryCode: strings.ToUpper(options.CountryCode), CountryName: options.CountryName,
		Gender: "unknown", AgeGroup: "senior",
	}
}

func parseKickoff(dateText, timeText string, location *time.Location) (time.Time, string, error) {
	dateText = strings.TrimSpace(dateText)
	for _, layout := range []string{"02/01/2006", "02/01/06", "2006-01-02", "02.01.2006", "2 Jan 2006", "Jan 2 2006"} {
		date, err := time.ParseInLocation(layout, dateText, location)
		if err != nil {
			continue
		}
		timeText = strings.TrimSpace(timeText)
		if timeText == "" {
			return date.UTC(), "date", nil
		}
		for _, timeLayout := range []string{"15:04", "3:04 PM", "15.04"} {
			clock, clockErr := time.ParseInLocation(timeLayout, timeText, location)
			if clockErr == nil {
				combined := time.Date(date.Year(), date.Month(), date.Day(), clock.Hour(), clock.Minute(), 0, 0, location)
				return combined.UTC(), "time", nil
			}
		}
		return time.Time{}, "", fmt.Errorf("invalid kickoff time %q", timeText)
	}
	return time.Time{}, "", fmt.Errorf("invalid date %q", dateText)
}

var scorePattern = regexp.MustCompile(`(?i)^\s*(\d+)\s*[-:]\s*(\d+)`)

func parseScore(row []string, columns map[string]int) (*int, *int, error) {
	homeText := value(row, columns, "fthg", "homescore", "scorehome")
	awayText := value(row, columns, "ftag", "awayscore", "scoreaway")
	if homeText != "" || awayText != "" {
		if homeText == "" || awayText == "" {
			return nil, nil, fmt.Errorf("both full-time score columns are required")
		}
		home, err := strconv.Atoi(homeText)
		if err != nil || home < 0 {
			return nil, nil, fmt.Errorf("invalid home score %q", homeText)
		}
		away, err := strconv.Atoi(awayText)
		if err != nil || away < 0 {
			return nil, nil, fmt.Errorf("invalid away score %q", awayText)
		}
		return &home, &away, nil
	}
	score := value(row, columns, "ft", "result", "score")
	if score == "" {
		return nil, nil, nil
	}
	parts := scorePattern.FindStringSubmatch(score)
	if len(parts) != 3 {
		return nil, nil, fmt.Errorf("invalid full-time score %q", score)
	}
	home, _ := strconv.Atoi(parts[1])
	away, _ := strconv.Atoi(parts[2])
	return &home, &away, nil
}

func value(row []string, columns map[string]int, names ...string) string {
	for _, name := range names {
		if index, ok := columns[name]; ok && index < len(row) {
			return strings.TrimSpace(row[index])
		}
	}
	return ""
}

func hasAny(columns map[string]int, names ...string) bool {
	for _, name := range names {
		if _, ok := columns[name]; ok {
			return true
		}
	}
	return false
}

func normalizeHeader(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, strings.TrimSpace(value))
}

func slug(value string) string {
	normalized := normalizeHeader(value)
	if normalized == "" {
		return "unknown"
	}
	return normalized
}
