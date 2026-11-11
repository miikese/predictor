package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"betpredictor/backend/internal/predictionengine"
	"betpredictor/backend/internal/repository"
	"github.com/jackc/pgx/v5"
)

type Server struct {
	repo              *repository.Repository
	location          *time.Location
	liveProviderCount int
	logger            *slog.Logger
	frontend          fs.FS
	predictor         predictionClient
}

type predictionClient interface {
	Predict(context.Context, any) (predictionengine.PredictionResult, error)
}

func New(
	repo *repository.Repository,
	timezone string,
	liveProviderCount int,
	frontend fs.FS,
	logger *slog.Logger,
	predictor predictionClient,
) (*Server, error) {
	location, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("load timezone: %w", err)
	}
	return &Server{
		repo: repo, location: location, liveProviderCount: liveProviderCount,
		frontend: frontend, logger: logger, predictor: predictor,
	}, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /ready", s.ready)
	mux.HandleFunc("GET /api/v1/matches", s.matches)
	mux.HandleFunc("GET /api/v1/coverage", s.coverage)
	mux.HandleFunc("GET /api/v1/status", s.status)
	mux.HandleFunc("POST /predict", s.predict)
	if s.frontend != nil {
		mux.Handle("GET /", http.FileServerFS(s.frontend))
	}
	return s.middleware(mux)
}

func (s *Server) predict(w http.ResponseWriter, r *http.Request) {
	if s.predictor == nil {
		writeError(w, http.StatusServiceUnavailable, "engine_unavailable", "Prediction engine is unavailable")
		return
	}
	var request struct {
		MatchID int64 `json:"match_id"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || request.MatchID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "A positive match_id is required")
		return
	}
	input, err := s.repo.PredictionRequest(r.Context(), request.MatchID, time.Now().UTC())
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "match_not_found", "Match was not found")
		return
	}
	if err != nil {
		s.logger.Error("load prediction input", "error", err)
		writeError(w, http.StatusInternalServerError, "query_failed", "Could not load prediction inputs")
		return
	}
	result, err := s.predictor.Predict(r.Context(), input)
	if err != nil {
		s.logger.Error("prediction engine", "error", err)
		writeError(w, http.StatusBadGateway, "prediction_failed", "Prediction engine could not produce a result")
		return
	}
	modelVersionID, err := s.repo.RegisterModelVersion(r.Context(), repository.ModelVersionSpec{
		Name: result.Model.Name, Version: result.Model.Version, Algorithm: result.Model.Algorithm,
		Parameters: result.Model.Parameters, TrainingDataCutoff: input.InputCutoff,
		DatasetFingerprint: result.Model.DatasetFingerprint,
	})
	if err != nil {
		s.logger.Error("register model version", "error", err)
		writeError(w, http.StatusInternalServerError, "storage_failed", "Could not register model version")
		return
	}
	eloHistory := make([]repository.EloRatingRecord, 0, len(result.EloHistory))
	for _, rating := range result.EloHistory {
		eloHistory = append(eloHistory, repository.EloRatingRecord{
			LeagueID: rating.LeagueID, TeamID: rating.TeamID, MatchID: rating.MatchID,
			RatingBefore: rating.RatingBefore, RatingAfter: rating.RatingAfter, AsOf: rating.AsOf,
		})
	}
	generatedAt := time.Now().UTC()
	predictionID, err := s.repo.SavePrediction(
		r.Context(), request.MatchID, modelVersionID, generatedAt, input.InputCutoff,
		result.Confidence, result.DataQuality, result.Output, eloHistory,
	)
	if err != nil {
		s.logger.Error("store prediction", "error", err)
		writeError(w, http.StatusInternalServerError, "storage_failed", "Could not store prediction")
		return
	}
	var output map[string]any
	if err := json.Unmarshal(result.Output, &output); err != nil {
		writeError(w, http.StatusInternalServerError, "encoding_failed", "Could not encode prediction")
		return
	}
	output["prediction_id"] = predictionID
	output["generated_at"] = generatedAt
	writeJSON(w, http.StatusOK, envelope{Data: output})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, envelope{Data: map[string]string{"status": "ok"}})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if err := s.repo.Ping(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable", "Database is not ready")
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]string{"status": "ready"}})
}

func (s *Server) matches(w http.ResponseWriter, r *http.Request) {
	dateText := r.URL.Query().Get("date")
	if dateText == "" {
		dateText = time.Now().In(s.location).Format(time.DateOnly)
	}
	date, err := time.ParseInLocation(time.DateOnly, dateText, s.location)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_date", "Date must use YYYY-MM-DD")
		return
	}
	items, err := s.repo.MatchesBetween(r.Context(), date.UTC(), date.AddDate(0, 0, 1).UTC())
	if err != nil {
		s.logger.Error("list matches", "error", err)
		writeError(w, http.StatusInternalServerError, "query_failed", "Could not load matches")
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: items, Meta: map[string]any{"date": dateText, "count": len(items)}})
}

func (s *Server) coverage(w http.ResponseWriter, r *http.Request) {
	items, err := s.repo.Coverage(r.Context())
	if err != nil {
		s.logger.Error("list coverage", "error", err)
		writeError(w, http.StatusInternalServerError, "query_failed", "Could not load data coverage")
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: items, Meta: map[string]any{"count": len(items)}})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	providers, err := s.repo.ProviderStatuses(r.Context())
	if err != nil {
		s.logger.Error("list provider status", "error", err)
		writeError(w, http.StatusInternalServerError, "query_failed", "Could not load provider status")
		return
	}
	message := "Live provider configured"
	if s.liveProviderCount == 0 {
		message = "No live provider configured. CSV-imported data remains available."
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{
		"live_provider_configured": s.liveProviderCount > 0,
		"message":                  message,
		"providers":                providers,
	}})
}

type envelope struct {
	Data  any            `json:"data,omitempty"`
	Meta  map[string]any `json:"meta,omitempty"`
	Error *apiError      `json:"error,omitempty"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSONStatus(w, status, envelope{Error: &apiError{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, value envelope) {
	writeJSONStatus(w, status, value)
}

func writeJSONStatus(w http.ResponseWriter, status int, value envelope) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
		if !strings.HasPrefix(r.URL.Path, "/health") {
			s.logger.Info("http request", "method", r.Method, "path", r.URL.Path, "duration", time.Since(started))
		}
	})
}

func Frontend(directory string) (fs.FS, error) {
	frontend := osDirFS(directory)
	if _, err := fs.Stat(frontend, "index.html"); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("frontend index not found in %s", directory)
		}
		return nil, err
	}
	return frontend, nil
}

var osDirFS = func(directory string) fs.FS { return fs.FS(os.DirFS(directory)) }
