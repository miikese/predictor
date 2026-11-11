package csvimport

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFootballDataCSV(t *testing.T) {
	file := filepath.Join(t.TempDir(), "results.csv")
	data := "Div,Date,Time,HomeTeam,AwayTeam,FTHG,FTAG,FTR\nE0,10/08/2025,16:00,Alpha,Beta,2,1,H\n"
	if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	provider, err := Load(Options{File: file, LeagueName: "Test League", Season: "2025", Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	fixtures := provider.AllFixtures()
	if len(fixtures) != 1 || fixtures[0].HomeScore == nil || *fixtures[0].HomeScore != 2 {
		t.Fatalf("unexpected fixture: %#v", fixtures)
	}
}

func TestOpenFootballCSVDateOnly(t *testing.T) {
	file := filepath.Join(t.TempDir(), "results.csv")
	data := "Round,Date,Team 1,FT,Team 2\n1,2025-08-10,Alpha,1-1,Beta\n"
	if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	provider, err := Load(Options{File: file, LeagueName: "Test League", Season: "2025", Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	fixture := provider.AllFixtures()[0]
	if fixture.KickoffPrecision != "date" || fixture.AwayScore == nil || *fixture.AwayScore != 1 {
		t.Fatalf("unexpected fixture: %#v", fixture)
	}
}
