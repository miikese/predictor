package footballdata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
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

func TestGetFixturesRangeUsesInclusiveDateParameters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("dateFrom"); got != "2026-10-22" {
			t.Fatalf("unexpected dateFrom: %s", got)
		}
		if got := r.URL.Query().Get("dateTo"); got != "2026-11-01" {
			t.Fatalf("unexpected dateTo: %s", got)
		}
		_, _ = w.Write([]byte(`{"matches":[]}`))
	}))
	defer server.Close()

	provider := New(server.URL, "test", nil, nil)
	from := time.Date(2026, time.October, 22, 18, 30, 0, 0, time.FixedZone("test", 3600))
	to := time.Date(2026, time.October, 31, 23, 0, 0, 0, time.UTC)
	fixtures, err := provider.GetFixturesRange(context.Background(), from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(fixtures) != 0 {
		t.Fatalf("expected no fixtures, got %d", len(fixtures))
	}
}

func TestGetFixturesUsesNextDateAsExclusiveEnd(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("dateFrom"); got != "2026-11-14" {
			t.Fatalf("unexpected dateFrom: %s", got)
		}
		if got := r.URL.Query().Get("dateTo"); got != "2026-11-15" {
			t.Fatalf("unexpected exclusive dateTo: %s", got)
		}
		_, _ = w.Write([]byte(`{"matches":[]}`))
	}))
	defer server.Close()

	provider := New(server.URL, "test", nil, nil)
	fixtures, err := provider.GetFixtures(context.Background(), time.Date(2026, time.November, 14, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(fixtures) != 0 {
		t.Fatalf("expected no fixtures, got %d", len(fixtures))
	}
}

func TestGetFixturesRangeRejectsMoreThanTenCalendarDays(t *testing.T) {
	provider := New("http://example.invalid", "test", nil, nil)
	from := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, time.October, 11, 0, 0, 0, 0, time.UTC)
	if _, err := provider.GetFixturesRange(context.Background(), from, to); err == nil {
		t.Fatal("expected oversized range to fail")
	}
}
