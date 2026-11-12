package forecast

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"betpredictor/backend/internal/predictionengine"
	"betpredictor/backend/internal/repository"
)

type Repository interface {
	PredictionRequest(context.Context, int64, time.Time) (repository.PredictionRequest, error)
	RegisterModelVersion(context.Context, repository.ModelVersionSpec) (int64, error)
	SavePrediction(
		context.Context,
		int64,
		int64,
		time.Time,
		time.Time,
		string,
		string,
		string,
		json.RawMessage,
		[]repository.EloRatingRecord,
	) (int64, error)
	PendingPredictionMatchIDs(
		context.Context, time.Time, time.Time, string, string,
	) ([]int64, error)
}

type Engine interface {
	Predict(context.Context, any) (predictionengine.PredictionResult, error)
	CurrentModel(context.Context) (predictionengine.Model, error)
}

type Service struct {
	repo   Repository
	engine Engine
}

type Stored struct {
	PredictionID int64
	GeneratedAt  time.Time
	Output       json.RawMessage
	Created      bool
}

type WindowResult struct {
	Candidates int      `json:"candidates"`
	Created    int      `json:"created"`
	Skipped    int      `json:"skipped"`
	Failed     int      `json:"failed"`
	Failures   []string `json:"failures,omitempty"`
}

func New(repo Repository, engine Engine) *Service {
	return &Service{repo: repo, engine: engine}
}

func (s *Service) CurrentModel(ctx context.Context) (predictionengine.Model, error) {
	return s.engine.CurrentModel(ctx)
}

func (s *Service) Generate(
	ctx context.Context, matchID int64, source string, now time.Time,
) (Stored, error) {
	input, err := s.repo.PredictionRequest(ctx, matchID, now)
	if err != nil {
		return Stored{}, err
	}
	result, err := s.engine.Predict(ctx, input)
	if err != nil {
		return Stored{}, fmt.Errorf("prediction engine: %w", err)
	}
	modelVersionID, err := s.repo.RegisterModelVersion(ctx, repository.ModelVersionSpec{
		Name: result.Model.Name, Version: result.Model.Version, Algorithm: result.Model.Algorithm,
		Parameters: result.Model.Parameters, TrainingDataCutoff: input.InputCutoff,
		DatasetFingerprint: result.Model.DatasetFingerprint,
	})
	if err != nil {
		return Stored{}, fmt.Errorf("register model version: %w", err)
	}
	eloHistory := make([]repository.EloRatingRecord, 0, len(result.EloHistory))
	for _, rating := range result.EloHistory {
		eloHistory = append(eloHistory, repository.EloRatingRecord{
			LeagueID: rating.LeagueID, TeamID: rating.TeamID, MatchID: rating.MatchID,
			RatingBefore: rating.RatingBefore, RatingAfter: rating.RatingAfter, AsOf: rating.AsOf,
		})
	}
	generatedAt := now.UTC()
	predictionID, err := s.repo.SavePrediction(
		ctx, matchID, modelVersionID, generatedAt, input.InputCutoff,
		result.Confidence, result.DataQuality, source, result.Output, eloHistory,
	)
	if errors.Is(err, repository.ErrScheduledPredictionExists) {
		return Stored{GeneratedAt: generatedAt, Output: result.Output, Created: false}, nil
	}
	if err != nil {
		return Stored{}, fmt.Errorf("save prediction: %w", err)
	}
	return Stored{
		PredictionID: predictionID,
		GeneratedAt:  generatedAt,
		Output:       result.Output,
		Created:      true,
	}, nil
}

func (s *Service) GenerateWindow(
	ctx context.Context, start time.Time, end time.Time,
) (WindowResult, error) {
	model, err := s.engine.CurrentModel(ctx)
	if err != nil {
		return WindowResult{}, fmt.Errorf("load current model: %w", err)
	}
	matchIDs, err := s.repo.PendingPredictionMatchIDs(
		ctx, start, end, model.Name, model.Version,
	)
	if err != nil {
		return WindowResult{}, fmt.Errorf("load pending matches: %w", err)
	}
	result := WindowResult{Candidates: len(matchIDs)}
	for _, matchID := range matchIDs {
		stored, generateErr := s.Generate(ctx, matchID, "scheduled", time.Now().UTC())
		if generateErr != nil {
			result.Failed++
			result.Failures = append(
				result.Failures,
				fmt.Sprintf("match %d: %s", matchID, generateErr),
			)
			continue
		}
		if stored.Created {
			result.Created++
		} else {
			result.Skipped++
		}
	}
	return result, nil
}
