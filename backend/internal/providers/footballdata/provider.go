package footballdata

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
			Headers:        map[string]string{"X-Auth-Token": key},
			RequestsPerMin: 10,
			Timeout:        20 * time.Second,
			Budget:         budget,
		}),
		quota: quota,
	}
}

func (p *Provider) Code() string { return "football-data" }
func (p *Provider) Name() string { return "football-data.org" }

func (p *Provider) Quota() domain.Quota {
	if p.quota == nil {
		return domain.Quota{}
	}
	return p.quota()
}

type competitionsResponse struct {
	Competitions []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
		Code string `json:"code"`
		Type string `json:"type"`
		Area struct {
			Name string `json:"name"`
			Code string `json:"code"`
		} `json:"area"`
		CurrentSeason *struct {
			StartDate string `json:"startDate"`
		} `json:"currentSeason"`
	} `json:"competitions"`
}

func (p *Provider) GetLeagues(ctx context.Context) ([]domain.League, error) {
	body, _, err := p.client.Get(ctx, p.baseURL+"/competitions", 24*time.Hour)
	if err != nil {
		return nil, err
	}
	var response competitionsResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("decode competitions: %w", err)
	}
	leagues := make([]domain.League, 0, len(response.Competitions))
	for _, item := range response.Competitions {
		season := ""
		if item.CurrentSeason != nil && len(item.CurrentSeason.StartDate) >= 4 {
			season = item.CurrentSeason.StartDate[:4]
		}
		externalID := item.Code
		if externalID == "" {
			externalID = strconv.Itoa(item.ID)
		}
		leagues = append(leagues, domain.League{
			ExternalID:    externalID,
			Name:          item.Name,
			CountryCode:   item.Area.Code,
			CountryName:   item.Area.Name,
			Type:          competitionType(item.Type),
			Gender:        "unknown",
			AgeGroup:      "senior",
			CurrentSeason: season,
			Coverage: map[string]bool{
				"fixtures": true, "results": true, "teams": true,
			},
		})
	}
	return leagues, nil
}

type matchesResponse struct {
	Matches []fdMatch `json:"matches"`
}

type fdMatch struct {
	ID          int       `json:"id"`
	UTCDate     time.Time `json:"utcDate"`
	Status      string    `json:"status"`
	Matchday    *int      `json:"matchday"`
	Stage       string    `json:"stage"`
	Competition struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
		Code string `json:"code"`
		Type string `json:"type"`
		Area struct {
			Name string `json:"name"`
			Code string `json:"code"`
		} `json:"area"`
	} `json:"competition"`
	Season struct {
		StartDate string `json:"startDate"`
	} `json:"season"`
	HomeTeam fdTeam `json:"homeTeam"`
	AwayTeam fdTeam `json:"awayTeam"`
	Score    struct {
		FullTime struct {
			Home *int `json:"home"`
			Away *int `json:"away"`
		} `json:"fullTime"`
	} `json:"score"`
}

type fdTeam struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	ShortName string `json:"shortName"`
	TLA       string `json:"tla"`
	Crest     string `json:"crest"`
}

func (p *Provider) GetFixtures(ctx context.Context, date time.Time) ([]domain.Fixture, error) {
	return p.GetFixturesRange(ctx, date, date)
}

func (p *Provider) GetFixturesRange(ctx context.Context, from, to time.Time) ([]domain.Fixture, error) {
	fromDate := dateOnlyUTC(from)
	toDate := dateOnlyUTC(to)
	if toDate.Before(fromDate) {
		return nil, fmt.Errorf("fixture range end must not precede start")
	}
	if toDate.Sub(fromDate) > 9*24*time.Hour {
		return nil, fmt.Errorf("fixture range must not exceed 10 calendar days")
	}
	providerEnd := toDate.AddDate(0, 0, 1)
	endpoint := p.baseURL + "/matches?dateFrom=" + fromDate.Format(time.DateOnly) + "&dateTo=" + providerEnd.Format(time.DateOnly)
	return p.getMatches(ctx, endpoint, 30*time.Minute)
}

func dateOnlyUTC(value time.Time) time.Time {
	value = value.UTC()
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.UTC)
}

func (p *Provider) GetResults(ctx context.Context, leagueID, season string) ([]domain.Result, error) {
	endpoint := fmt.Sprintf("%s/competitions/%s/matches?season=%s&status=FINISHED", p.baseURL, url.PathEscape(leagueID), url.QueryEscape(season))
	return p.getMatches(ctx, endpoint, 12*time.Hour)
}

func (p *Provider) getMatches(ctx context.Context, endpoint string, ttl time.Duration) ([]domain.Fixture, error) {
	body, _, err := p.client.Get(ctx, endpoint, ttl)
	if err != nil {
		return nil, err
	}
	var response matchesResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("decode matches: %w", err)
	}
	fixtures := make([]domain.Fixture, 0, len(response.Matches))
	for _, item := range response.Matches {
		leagueRef := item.Competition.Code
		if leagueRef == "" {
			leagueRef = strconv.Itoa(item.Competition.ID)
		}
		season := "unknown"
		if len(item.Season.StartDate) >= 4 {
			season = item.Season.StartDate[:4]
		}
		round := item.Stage
		if item.Matchday != nil {
			round = strconv.Itoa(*item.Matchday)
		}
		fixtures = append(fixtures, domain.Fixture{
			ExternalID: strconv.Itoa(item.ID),
			League: domain.League{
				ExternalID: leagueRef, Name: item.Competition.Name,
				CountryCode: item.Competition.Area.Code, CountryName: item.Competition.Area.Name,
				Type: competitionType(item.Competition.Type), Gender: "unknown", AgeGroup: "senior",
				CurrentSeason: season,
				Coverage:      map[string]bool{"fixtures": true, "results": true, "teams": true},
			},
			Season: season, Round: round, KickoffAt: item.UTCDate, KickoffPrecision: "time",
			Status: mapStatus(item.Status), Home: mapTeam(item.HomeTeam), Away: mapTeam(item.AwayTeam),
			HomeScore: item.Score.FullTime.Home, AwayScore: item.Score.FullTime.Away,
		})
	}
	return fixtures, nil
}

type teamsResponse struct {
	Teams []fdTeam `json:"teams"`
}

func (p *Provider) GetTeams(ctx context.Context, leagueID, season string) ([]domain.Team, error) {
	endpoint := fmt.Sprintf("%s/competitions/%s/teams?season=%s", p.baseURL, url.PathEscape(leagueID), url.QueryEscape(season))
	body, _, err := p.client.Get(ctx, endpoint, 12*time.Hour)
	if err != nil {
		return nil, err
	}
	var response teamsResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("decode teams: %w", err)
	}
	teams := make([]domain.Team, 0, len(response.Teams))
	for _, item := range response.Teams {
		teams = append(teams, mapTeam(item))
	}
	return teams, nil
}

func mapTeam(item fdTeam) domain.Team {
	return domain.Team{
		ExternalID: strconv.Itoa(item.ID), Name: item.Name, ShortName: item.ShortName,
		Gender: "unknown", AgeGroup: "senior", CrestURL: item.Crest,
	}
}

func competitionType(value string) string {
	switch strings.ToUpper(value) {
	case "LEAGUE":
		return "league"
	case "CUP":
		return "cup"
	default:
		return "other"
	}
}

func mapStatus(value string) string {
	switch strings.ToUpper(value) {
	case "SCHEDULED":
		return "scheduled"
	case "TIMED":
		return "timed"
	case "IN_PLAY", "LIVE":
		return "in_progress"
	case "PAUSED":
		return "paused"
	case "FINISHED":
		return "finished"
	case "POSTPONED":
		return "postponed"
	case "SUSPENDED":
		return "suspended"
	case "CANCELLED":
		return "cancelled"
	case "AWARDED":
		return "awarded"
	default:
		return "unknown"
	}
}
