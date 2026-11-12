package forecast

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"betpredictor/backend/internal/predictionengine"
	"betpredictor/backend/internal/repository"
)

type fakeRepository struct {
	pending     []int64
	sources     []string
	duplicateID int64
}

func (f *fakeRepository) PredictionRequest(
	_ context.Context, matchID int64, now time.Time,
) (repository.PredictionRequest, error) {
	return repository.PredictionRequest{
		Target: repository.EngineMatch{
			MatchID: matchID, LeagueID: 1, KickoffAt: now.Add(time.Hour),
			KickoffPrecision: "time", Status: "timed",
		},
		InputCutoff: now,
	}, nil
}

func (f *fakeRepository) RegisterModelVersion(
	context.Context, repository.ModelVersionSpec,
) (int64, error) {
	return 9, nil
}

func (f *fakeRepository) SavePrediction(
	_ context.Context,
	matchID int64,
	_ int64,
	_ time.Time,
	_ time.Time,
	_ string,
	_ string,
	source string,
	_ json.RawMessage,
	_ []repository.EloRatingRecord,
) (int64, error) {
	f.sources = append(f.sources, source)
	if matchID == f.duplicateID {
		return 0, repository.ErrScheduledPredictionExists
	}
	return matchID + 100, nil
}

func (f *fakeRepository) PendingPredictionMatchIDs(
	context.Context, time.Time, time.Time, string, string,
) ([]int64, error) {
	return f.pending, nil
}

type fakeEngine struct{}

func (fakeEngine) Predict(
	context.Context, any,
) (predictionengine.PredictionResult, error) {
	return predictionengine.PredictionResult{
		Model: predictionengine.Model{
			Name: "model", Version: "1", Algorithm: "test",
			Parameters: map[string]any{}, DatasetFingerprint: "fingerprint",
		},
		Confidence: "high", DataQuality: "good",
		Output: json.RawMessage(`{"status":"predicted"}`),
	}, nil
}

func (fakeEngine) CurrentModel(context.Context) (predictionengine.Model, error) {
	return predictionengine.Model{Name: "model", Version: "1"}, nil
}

func TestGenerateWindowCreatesScheduledPredictionsAndSkipsDuplicate(t *testing.T) {
	repo := &fakeRepository{pending: []int64{1, 2}, duplicateID: 2}
	result, err := New(repo, fakeEngine{}).GenerateWindow(
		context.Background(), time.Now(), time.Now().Add(24*time.Hour),
	)
	if err != nil {
		t.Fatal(err)
	}
	if result.Candidates != 2 || result.Created != 1 || result.Skipped != 1 || result.Failed != 0 {
		t.Fatalf("unexpected result: %#v", result)
	}
	for _, source := range repo.sources {
		if source != "scheduled" {
			t.Fatalf("expected scheduled source, got %q", source)
		}
	}
}
