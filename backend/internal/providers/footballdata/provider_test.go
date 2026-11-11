package footballdata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGetLeagues(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Token") != "test" {
			t.Fatal("missing authentication header")
		}
		_, _ = w.Write([]byte(`{"competitions":[{"id":2021,"name":"Premier League","code":"PL","type":"LEAGUE","area":{"name":"England","code":"ENG"},"currentSeason":{"startDate":"2026-08-01"}}]}`))
	}))
	defer server.Close()

	provider := New(server.URL, "test", nil, nil)
	leagues, err := provider.GetLeagues(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(leagues) != 1 || leagues[0].ExternalID != "PL" || leagues[0].CurrentSeason != "2026" {
		t.Fatalf("unexpected leagues: %#v", leagues)
	}
}
