package apifootball

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGetLeaguesUsesCurrentSeasonCoverage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-apisports-key") != "key" {
			t.Fatal("missing API key")
		}
		_, _ = w.Write([]byte(`{"errors":{},"response":[{"league":{"id":1,"name":"League","type":"League"},"country":{"name":"Nigeria","code":"NG"},"seasons":[{"year":2026,"current":true,"coverage":{"fixtures":{"events":true,"lineups":false,"statistics_fixtures":true,"statistics_players":false},"injuries":false}}]}]}`))
	}))
	defer server.Close()

	provider := New(server.URL, "key", nil, nil)
	leagues, err := provider.GetLeagues(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(leagues) != 1 || !leagues[0].Coverage["events"] || leagues[0].Coverage["lineups"] {
		t.Fatalf("unexpected coverage: %#v", leagues)
	}
}
