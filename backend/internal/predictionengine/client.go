package predictionengine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	baseURL          string
	httpClient       *http.Client
	evaluationClient *http.Client
}

type Model struct {
	Name               string         `json:"name"`
	Version            string         `json:"version"`
	Algorithm          string         `json:"algorithm"`
	Parameters         map[string]any `json:"parameters"`
	DatasetFingerprint string         `json:"dataset_fingerprint"`
}

type EloHistory struct {
	LeagueID     int64     `json:"league_id"`
	TeamID       int64     `json:"team_id"`
	MatchID      int64     `json:"match_id"`
	RatingBefore float64   `json:"rating_before"`
	RatingAfter  float64   `json:"rating_after"`
	AsOf         time.Time `json:"as_of"`
}

type PredictionResult struct {
	Model       Model        `json:"model"`
	InputCutoff time.Time    `json:"input_cutoff"`
	Confidence  string       `json:"confidence"`
	DataQuality string       `json:"data_quality"`
	Status      string       `json:"status"`
	EloHistory  []EloHistory `json:"elo_history"`
	Output      json.RawMessage
}

type EvaluationResult struct {
	Model            Model                         `json:"model"`
	HoldoutStrategy  string                        `json:"holdout_strategy"`
	EvaluatedMatches int                           `json:"evaluated_matches"`
	Metrics          map[string]map[string]float64 `json:"metrics"`
	Raw              json.RawMessage               `json:"-"`
}

func New(baseURL string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			Timeout: 5 * time.Minute,
		},
		evaluationClient: &http.Client{
			Timeout: 15 * time.Minute,
		},
	}
}

func (c *Client) Predict(ctx context.Context, request any) (PredictionResult, error) {
	body, err := c.post(ctx, "/predict", request)
	if err != nil {
		return PredictionResult{}, err
	}
	var result PredictionResult
	if err := json.Unmarshal(body, &result); err != nil {
		return PredictionResult{}, fmt.Errorf("decode engine prediction: %w", err)
	}
	var output map[string]json.RawMessage
	if err := json.Unmarshal(body, &output); err != nil {
		return PredictionResult{}, fmt.Errorf("decode engine output: %w", err)
	}
	delete(output, "elo_history")
	result.Output, err = json.Marshal(output)
	if err != nil {
		return PredictionResult{}, err
	}
	return result, nil
}

func (c *Client) CurrentModel(ctx context.Context) (Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/model", nil)
	if err != nil {
		return Model{}, err
	}
	req.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(req)
	if err != nil {
		return Model{}, fmt.Errorf("prediction engine request: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return Model{}, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return Model{}, fmt.Errorf(
			"prediction engine returned HTTP %d: %s",
			response.StatusCode,
			truncate(body, 500),
		)
	}
	var model Model
	if err := json.Unmarshal(body, &model); err != nil {
		return Model{}, fmt.Errorf("decode engine model: %w", err)
	}
	return model, nil
}

func (c *Client) Evaluate(ctx context.Context, request any) (EvaluationResult, error) {
	body, err := c.postWithClient(ctx, c.evaluationClient, "/evaluate", request)
	if err != nil {
		return EvaluationResult{}, err
	}
	var result EvaluationResult
	if err := json.Unmarshal(body, &result); err != nil {
		return EvaluationResult{}, fmt.Errorf("decode engine evaluation: %w", err)
	}
	result.Raw = body
	return result, nil
}

func (c *Client) post(ctx context.Context, path string, value any) (json.RawMessage, error) {
	return c.postWithClient(ctx, c.httpClient, path, value)
}

func (c *Client) postWithClient(
	ctx context.Context,
	httpClient *http.Client,
	path string,
	value any,
) (json.RawMessage, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	response, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("prediction engine request: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 50<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("prediction engine returned HTTP %d: %s", response.StatusCode, truncate(body, 500))
	}
	return body, nil
}

func truncate(value []byte, limit int) string {
	if len(value) <= limit {
		return string(value)
	}
	return string(value[:limit])
}
