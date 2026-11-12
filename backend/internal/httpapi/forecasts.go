package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"time"

	"betpredictor/backend/internal/predictionengine"
	"betpredictor/backend/internal/repository"
)

type storedPrediction struct {
	Status     string `json:"status"`
	Prediction *struct {
		Probabilities map[string]float64            `json:"1x2"`
		ExpectedGoals map[string]float64            `json:"expected_goals"`
		OverUnder     map[string]map[string]float64 `json:"over_under"`
		BTTS          map[string]float64            `json:"btts"`
		Scorelines    []map[string]any              `json:"most_likely_scorelines"`
	} `json:"prediction"`
	Disclaimer string `json:"disclaimer"`
}

type forecastView struct {
	PredictionID     int64                         `json:"prediction_id"`
	MatchID          int64                         `json:"match_id"`
	League           string                        `json:"league"`
	Country          string                        `json:"country"`
	KickoffAt        time.Time                     `json:"kickoff_at"`
	KickoffPrecision string                        `json:"kickoff_precision"`
	MatchStatus      string                        `json:"match_status"`
	HomeTeam         string                        `json:"home_team"`
	AwayTeam         string                        `json:"away_team"`
	HomeScore        *int                          `json:"home_score"`
	AwayScore        *int                          `json:"away_score"`
	GeneratedAt      time.Time                     `json:"generated_at"`
	InputCutoff      time.Time                     `json:"input_cutoff"`
	GenerationSource string                        `json:"generation_source"`
	Confidence       string                        `json:"confidence"`
	DataQuality      string                        `json:"data_quality"`
	ModelName        string                        `json:"model_name"`
	ModelVersion     string                        `json:"model_version"`
	PredictionStatus string                        `json:"prediction_status"`
	Probabilities    map[string]float64            `json:"probabilities,omitempty"`
	ExpectedGoals    map[string]float64            `json:"expected_goals,omitempty"`
	OverUnder        map[string]map[string]float64 `json:"over_under,omitempty"`
	BTTS             map[string]float64            `json:"btts,omitempty"`
	Scorelines       []map[string]any              `json:"most_likely_scorelines,omitempty"`
	Analysis         analystView                   `json:"analysis"`
	StrengthScore    float64                       `json:"strength_score,omitempty"`
	Disclaimer       string                        `json:"disclaimer"`
}

type analystView struct {
	Headline    string   `json:"headline"`
	GoalOutlook string   `json:"goal_outlook"`
	Notes       []string `json:"notes"`
}

type performanceAccumulator struct {
	modelName    string
	modelVersion string
	rows         []performanceRow
}

type performanceRow struct {
	probabilities map[string]float64
	actual        string
}

type performanceView struct {
	ModelName       string            `json:"model_name"`
	ModelVersion    string            `json:"model_version"`
	Status          string            `json:"status"`
	Evaluated       int               `json:"evaluated_predictions"`
	Accuracy        *float64          `json:"accuracy,omitempty"`
	LogLoss         *float64          `json:"log_loss,omitempty"`
	BrierScore      *float64          `json:"brier_score,omitempty"`
	CalibrationBins []calibrationView `json:"calibration_bins"`
}

type calibrationView struct {
	Range              string  `json:"range"`
	Count              int     `json:"count"`
	AverageProbability float64 `json:"average_probability"`
	ObservedAccuracy   float64 `json:"observed_accuracy"`
}

func (s *Server) forecasts(w http.ResponseWriter, r *http.Request) {
	start, end, dateText, ok := s.requestedDate(w, r)
	if !ok {
		return
	}
	records, err := s.repo.ForecastsBetween(r.Context(), start, end)
	if err != nil {
		s.logger.Error("list forecasts", "error", err)
		writeError(w, http.StatusInternalServerError, "query_failed", "Could not load forecasts")
		return
	}
	items := make([]forecastView, 0, len(records))
	for _, record := range records {
		view, parseErr := buildForecastView(record)
		if parseErr != nil {
			s.logger.Error("decode stored forecast", "prediction_id", record.PredictionID, "error", parseErr)
			continue
		}
		items = append(items, view)
	}
	writeJSON(w, http.StatusOK, envelope{
		Data: items,
		Meta: map[string]any{
			"date": dateText, "count": len(items),
			"disclaimer": "Forecasts are estimates, not guaranteed outcomes.",
		},
	})
}

func (s *Server) strongestForecasts(w http.ResponseWriter, r *http.Request) {
	start, end, dateText, ok := s.requestedDate(w, r)
	if !ok {
		return
	}
	limit := 5
	if text := r.URL.Query().Get("limit"); text != "" {
		parsed, err := strconv.Atoi(text)
		if err != nil || parsed < 1 || parsed > 20 {
			writeError(w, http.StatusBadRequest, "invalid_limit", "Limit must be between 1 and 20")
			return
		}
		limit = parsed
	}
	records, err := s.repo.ForecastsBetween(r.Context(), start, end)
	if err != nil {
		s.logger.Error("list strongest forecasts", "error", err)
		writeError(w, http.StatusInternalServerError, "query_failed", "Could not load forecasts")
		return
	}
	items := make([]forecastView, 0, len(records))
	for _, record := range records {
		view, parseErr := buildForecastView(record)
		if parseErr == nil && view.Probabilities != nil && view.DataQuality != "insufficient" {
			items = append(items, view)
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].StrengthScore == items[j].StrengthScore {
			return items[i].KickoffAt.Before(items[j].KickoffAt)
		}
		return items[i].StrengthScore > items[j].StrengthScore
	})
	if len(items) > limit {
		items = items[:limit]
	}
	writeJSON(w, http.StatusOK, envelope{
		Data: items,
		Meta: map[string]any{
			"date": dateText, "count": len(items),
			"ranking_basis": "Confidence tier, data quality, leading probability and separation from the next outcome.",
			"disclaimer":    "Ranking identifies comparatively stronger model forecasts, not guaranteed results.",
		},
	})
}

func (s *Server) performance(w http.ResponseWriter, r *http.Request) {
	records, err := s.repo.CompletedForecasts(r.Context())
	if err != nil {
		s.logger.Error("load forecast performance", "error", err)
		writeError(w, http.StatusInternalServerError, "query_failed", "Could not load performance")
		return
	}
	groups := map[string]*performanceAccumulator{}
	for _, record := range records {
		view, parseErr := buildForecastView(record)
		if parseErr != nil || view.Probabilities == nil || record.HomeScore == nil || record.AwayScore == nil {
			continue
		}
		key := record.ModelName + "\x00" + record.ModelVersion
		if groups[key] == nil {
			groups[key] = &performanceAccumulator{
				modelName: record.ModelName, modelVersion: record.ModelVersion,
			}
		}
		groups[key].rows = append(groups[key].rows, performanceRow{
			probabilities: view.Probabilities,
			actual:        actualOutcome(*record.HomeScore, *record.AwayScore),
		})
	}
	items := make([]performanceView, 0, len(groups))
	for _, group := range groups {
		items = append(items, calculatePerformance(group))
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].ModelName == items[j].ModelName {
			return items[i].ModelVersion > items[j].ModelVersion
		}
		return items[i].ModelName < items[j].ModelName
	})
	model, modelErr := s.currentModel(r.Context())
	meta := map[string]any{
		"method": "Latest valid pre-kickoff forecast per match and model version; post-kickoff predictions are excluded.",
	}
	if modelErr == nil {
		meta["current_model"] = model
	}
	writeJSON(w, http.StatusOK, envelope{Data: items, Meta: meta})
}

func (s *Server) requestedDate(
	w http.ResponseWriter, r *http.Request,
) (time.Time, time.Time, string, bool) {
	dateText := r.URL.Query().Get("date")
	if dateText == "" {
		dateText = time.Now().In(s.location).Format(time.DateOnly)
	}
	date, err := time.ParseInLocation(time.DateOnly, dateText, s.location)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_date", "Date must use YYYY-MM-DD")
		return time.Time{}, time.Time{}, "", false
	}
	return date.UTC(), date.AddDate(0, 0, 1).UTC(), dateText, true
}

func (s *Server) currentModel(ctx context.Context) (predictionengine.Model, error) {
	if s.forecaster == nil {
		return predictionengine.Model{}, fmt.Errorf("prediction engine is unavailable")
	}
	return s.forecaster.CurrentModel(ctx)
}

func buildForecastView(record repository.ForecastRecord) (forecastView, error) {
	var stored storedPrediction
	if err := json.Unmarshal(record.Output, &stored); err != nil {
		return forecastView{}, err
	}
	view := forecastView{
		PredictionID: record.PredictionID, MatchID: record.MatchID,
		League: record.League, Country: record.Country, KickoffAt: record.KickoffAt,
		KickoffPrecision: record.KickoffPrecision, MatchStatus: record.MatchStatus,
		HomeTeam: record.HomeTeam, AwayTeam: record.AwayTeam,
		HomeScore: record.HomeScore, AwayScore: record.AwayScore,
		GeneratedAt: record.GeneratedAt, InputCutoff: record.InputCutoff,
		GenerationSource: record.GenerationSource,
		Confidence:       record.Confidence, DataQuality: record.DataQuality,
		ModelName: record.ModelName, ModelVersion: record.ModelVersion,
		PredictionStatus: stored.Status, Disclaimer: stored.Disclaimer,
	}
	if stored.Prediction == nil {
		view.Analysis = analystView{
			Headline:    "Insufficient data for a reliable forecast.",
			GoalOutlook: "Goal analysis is unavailable.",
			Notes:       []string{"Missing evidence is not replaced with assumed values."},
		}
		return view, nil
	}
	view.Probabilities = stored.Prediction.Probabilities
	view.ExpectedGoals = stored.Prediction.ExpectedGoals
	view.OverUnder = stored.Prediction.OverUnder
	view.BTTS = stored.Prediction.BTTS
	view.Scorelines = stored.Prediction.Scorelines
	view.Analysis = analyseForecast(view)
	view.StrengthScore = strengthScore(view)
	return view, nil
}

func analyseForecast(view forecastView) analystView {
	leader, leading, second := leadingOutcome(view.Probabilities)
	label := map[string]string{
		"home": view.HomeTeam, "draw": "The draw", "away": view.AwayTeam,
	}[leader]
	headline := fmt.Sprintf("%s has the highest model probability at %.0f%%.", label, leading*100)
	margin := leading - second
	notes := []string{
		fmt.Sprintf("Confidence: %s; data quality: %s.", view.Confidence, view.DataQuality),
		fmt.Sprintf("Leading-outcome separation: %.0f percentage points.", margin*100),
	}
	if homeXG, homeOK := view.ExpectedGoals["home"]; homeOK {
		if awayXG, awayOK := view.ExpectedGoals["away"]; awayOK {
			notes = append(notes, fmt.Sprintf(
				"Expected goals: %s %.2f, %s %.2f.",
				view.HomeTeam, homeXG, view.AwayTeam, awayXG,
			))
		}
	}
	if yes, ok := view.BTTS["yes"]; ok {
		notes = append(notes, fmt.Sprintf("Both-teams-to-score probability: %.0f%%.", yes*100))
	}
	if margin < 0.05 {
		notes = append(notes, "The outcome distribution is tightly balanced.")
	}
	goalOutlook := "The goal distribution is balanced around 2.5 goals."
	if market, ok := view.OverUnder["2.5"]; ok {
		switch {
		case market["over"] >= 0.60:
			goalOutlook = fmt.Sprintf("The model leans toward over 2.5 goals at %.0f%%.", market["over"]*100)
		case market["under"] >= 0.60:
			goalOutlook = fmt.Sprintf("The model leans toward under 2.5 goals at %.0f%%.", market["under"]*100)
		}
	}
	return analystView{Headline: headline, GoalOutlook: goalOutlook, Notes: notes}
}

func strengthScore(view forecastView) float64 {
	_, leading, second := leadingOutcome(view.Probabilities)
	confidenceFactor := map[string]float64{"high": 1.0, "medium": 0.85, "low": 0.65}[view.Confidence]
	qualityFactor := map[string]float64{"good": 1.0, "limited": 0.75, "insufficient": 0.0}[view.DataQuality]
	score := 100 * confidenceFactor * qualityFactor * (0.75*leading + 0.25*(leading-second))
	return math.Round(score*10) / 10
}

func leadingOutcome(probabilities map[string]float64) (string, float64, float64) {
	type outcomeProbability struct {
		name        string
		probability float64
	}
	values := make([]outcomeProbability, 0, 3)
	for _, name := range []string{"home", "draw", "away"} {
		values = append(values, outcomeProbability{name: name, probability: probabilities[name]})
	}
	sort.SliceStable(values, func(i, j int) bool {
		return values[i].probability > values[j].probability
	})
	return values[0].name, values[0].probability, values[1].probability
}

func calculatePerformance(group *performanceAccumulator) performanceView {
	view := performanceView{
		ModelName: group.modelName, ModelVersion: group.modelVersion,
		Evaluated: len(group.rows), CalibrationBins: []calibrationView{},
	}
	if len(group.rows) == 0 {
		view.Status = "insufficient_data"
		return view
	}
	view.Status = "measured"
	correct := 0
	logLoss := 0.0
	brier := 0.0
	type binTotals struct {
		count       int
		probability float64
		correct     int
	}
	bins := map[int]*binTotals{}
	for _, row := range group.rows {
		leader, leading, _ := leadingOutcome(row.probabilities)
		if leader == row.actual {
			correct++
		}
		logLoss -= math.Log(math.Max(1e-15, row.probabilities[row.actual]))
		for _, outcome := range []string{"home", "draw", "away"} {
			observed := 0.0
			if outcome == row.actual {
				observed = 1.0
			}
			difference := row.probabilities[outcome] - observed
			brier += difference * difference
		}
		bucket := min(9, int(leading*10))
		if bins[bucket] == nil {
			bins[bucket] = &binTotals{}
		}
		bins[bucket].count++
		bins[bucket].probability += leading
		if leader == row.actual {
			bins[bucket].correct++
		}
	}
	accuracy := float64(correct) / float64(len(group.rows))
	averageLogLoss := logLoss / float64(len(group.rows))
	averageBrier := brier / float64(len(group.rows))
	view.Accuracy = &accuracy
	view.LogLoss = &averageLogLoss
	view.BrierScore = &averageBrier
	keys := make([]int, 0, len(bins))
	for key := range bins {
		keys = append(keys, key)
	}
	sort.Ints(keys)
	for _, key := range keys {
		bin := bins[key]
		view.CalibrationBins = append(view.CalibrationBins, calibrationView{
			Range:              fmt.Sprintf("%d–%d%%", key*10, (key+1)*10),
			Count:              bin.count,
			AverageProbability: bin.probability / float64(bin.count),
			ObservedAccuracy:   float64(bin.correct) / float64(bin.count),
		})
	}
	return view
}

func actualOutcome(homeScore int, awayScore int) string {
	if homeScore > awayScore {
		return "home"
	}
	if homeScore < awayScore {
		return "away"
	}
	return "draw"
}
