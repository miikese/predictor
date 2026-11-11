package apifootball

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"betpredictor/backend/internal/domain"
	"betpredictor/backend/internal/providers/httpclient"
)

type Provider struct {
	baseURL string
	client  *httpclient.Client
	quota   func() domain.Quota
}

func New(baseURL, key string, budget httpclient.Budget, quota func() domain.Quota) *Provider {
	return &Provider{
		baseURL: strings.TrimRight(baseURL, "/"),
		client: httpclient.New(httpclient.Config{
			Headers:        map[string]string{"x-apisports-key": key},
			RequestsPerMin: 10,
			Timeout:        20 * time.Second,
			Budget:         budget,
		}),
		quota: quota,
	}
}

func (p *Provider) Code() string { return "api-football" }
func (p *Provider) Name() string { return "API-Football" }

func (p *Provider) Quota() domain.Quota {
	if p.quota == nil {
		return domain.Quota{}
	}
	return p.quota()
}

type envelope[T any] struct {
	Errors   json.RawMessage `json:"errors"`
	Response []T             `json:"response"`
}

type leagueItem struct {
	League struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"league"`
	Country struct {
		Name string `json:"name"`
		Code string `json:"code"`
	} `json:"country"`
	Seasons []struct {
		Year     int  `json:"year"`
		Current  bool `json:"current"`
		Coverage struct {
			Fixtures struct {
				Events             bool `json:"events"`
				Lineups            bool `json:"lineups"`
				StatisticsFixtures bool `json:"statistics_fixtures"`
				StatisticsPlayers  bool `json:"statistics_players"`
			} `json:"fixtures"`
			Injuries bool `json:"injuries"`
		} `json:"coverage"`
	} `json:"seasons"`
}

func (p *Provider) GetLeagues(ctx context.Context) ([]domain.League, error) {
	var response envelope[leagueItem]
	if err := p.get(ctx, p.baseURL+"/leagues", 24*time.Hour, &response); err != nil {
		return nil, err
	}
	leagues := make([]domain.League, 0, len(response.Response))
	for _, item := range response.Response {
		season := ""
		coverage := map[string]bool{"fixtures": true, "results": true, "teams": true}
		for _, candidate := range item.Seasons {
			if candidate.Current {
				season = strconv.Itoa(candidate.Year)
				coverage["events"] = candidate.Coverage.Fixtures.Events
				coverage["lineups"] = candidate.Coverage.Fixtures.Lineups
				coverage["fixture_statistics"] = candidate.Coverage.Fixtures.StatisticsFixtures
				coverage["player_statistics"] = candidate.Coverage.Fixtures.StatisticsPlayers
				coverage["injuries"] = candidate.Coverage.Injuries
				break
			}
		}
		leagues = append(leagues, domain.League{
			ExternalID: strconv.Itoa(item.League.ID), Name: item.League.Name,
			CountryCode: item.Country.Code, CountryName: item.Country.Name,
			Type: competitionType(item.League.Type), Gender: "unknown", AgeGroup: "senior",
			CurrentSeason: season, Coverage: coverage,
		})
	}
	return leagues, nil
}

type fixtureItem struct {
	Fixture struct {
		ID     int       `json:"id"`
		Date   time.Time `json:"date"`
		Status struct {
			Short string `json:"short"`
		} `json:"status"`
	} `json:"fixture"`
	League struct {
		ID      int    `json:"id"`
		Name    string `json:"name"`
		Country string `json:"country"`
		Season  int    `json:"season"`
		Round   string `json:"round"`
	} `json:"league"`
	Teams struct {
		Home apiTeam `json:"home"`
		Away apiTeam `json:"away"`
	} `json:"teams"`
	Score struct {
		Fulltime struct {
			Home *int `json:"home"`
			Away *int `json:"away"`
		} `json:"fulltime"`
	} `json:"score"`
}

type apiTeam struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Logo string `json:"logo"`
}

func (p *Provider) GetFixtures(ctx context.Context, date time.Time) ([]domain.Fixture, error) {
	endpoint := p.baseURL + "/fixtures?date=" + url.QueryEscape(date.Format(time.DateOnly))
	return p.getFixtures(ctx, endpoint, 6*time.Hour)
}

func (p *Provider) GetResults(ctx context.Context, leagueID, season string) ([]domain.Result, error) {
	endpoint := fmt.Sprintf("%s/fixtures?league=%s&season=%s&status=FT", p.baseURL, url.QueryEscape(leagueID), url.QueryEscape(season))
	return p.getFixtures(ctx, endpoint, 24*time.Hour)
}

func (p *Provider) getFixtures(ctx context.Context, endpoint string, ttl time.Duration) ([]domain.Fixture, error) {
	var response envelope[fixtureItem]
	if err := p.get(ctx, endpoint, ttl, &response); err != nil {
		return nil, err
	}
	fixtures := make([]domain.Fixture, 0, len(response.Response))
	for _, item := range response.Response {
		fixtures = append(fixtures, domain.Fixture{
			ExternalID: strconv.Itoa(item.Fixture.ID),
			League: domain.League{
				ExternalID: strconv.Itoa(item.League.ID), Name: item.League.Name,
				CountryName: item.League.Country, Type: "league", Gender: "unknown", AgeGroup: "senior",
				CurrentSeason: strconv.Itoa(item.League.Season),
				Coverage:      map[string]bool{"fixtures": true, "results": true, "teams": true},
			},
			Season: strconv.Itoa(item.League.Season), Round: item.League.Round,
			KickoffAt: item.Fixture.Date, KickoffPrecision: "time", Status: mapStatus(item.Fixture.Status.Short),
			Home: mapTeam(item.Teams.Home), Away: mapTeam(item.Teams.Away),
			HomeScore: item.Score.Fulltime.Home, AwayScore: item.Score.Fulltime.Away,
		})
	}
	return fixtures, nil
}

type teamItem struct {
	Team apiTeam `json:"team"`
}

func (p *Provider) GetTeams(ctx context.Context, leagueID, season string) ([]domain.Team, error) {
	endpoint := fmt.Sprintf("%s/teams?league=%s&season=%s", p.baseURL, url.QueryEscape(leagueID), url.QueryEscape(season))
	var response envelope[teamItem]
	if err := p.get(ctx, endpoint, 24*time.Hour, &response); err != nil {
		return nil, err
	}
	teams := make([]domain.Team, 0, len(response.Response))
	for _, item := range response.Response {
		teams = append(teams, mapTeam(item.Team))
	}
	return teams, nil
}

func (p *Provider) get(ctx context.Context, endpoint string, ttl time.Duration, target any) error {
	body, _, err := p.client.Get(ctx, endpoint, ttl)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("decode API-Football response: %w", err)
	}
	var base struct {
		Errors json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(body, &base); err == nil {
		errorsText := strings.TrimSpace(string(base.Errors))
		if errorsText != "" && errorsText != "{}" && errorsText != "[]" && errorsText != "null" {
			return fmt.Errorf("API-Football error: %s", errorsText)
		}
	}
	return nil
}

func mapTeam(item apiTeam) domain.Team {
	return domain.Team{
		ExternalID: strconv.Itoa(item.ID), Name: item.Name,
		Gender: "unknown", AgeGroup: "senior", CrestURL: item.Logo,
	}
}

func competitionType(value string) string {
	if strings.EqualFold(value, "cup") {
		return "cup"
	}
	return "league"
}

func mapStatus(value string) string {
	switch strings.ToUpper(value) {
	case "TBD", "NS":
		return "scheduled"
	case "1H", "2H", "ET", "P", "LIVE":
		return "in_progress"
	case "HT", "BT":
		return "paused"
	case "FT", "AET", "PEN":
		return "finished"
	case "PST":
		return "postponed"
	case "SUSP", "INT":
		return "suspended"
	case "CANC", "ABD":
		return "cancelled"
	case "AWD", "WO":
		return "awarded"
	default:
		return "unknown"
	}
}
