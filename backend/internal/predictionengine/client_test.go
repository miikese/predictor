package predictionengine

import (
	"testing"
	"time"
)

func TestEvaluationTimeoutIsBoundedAndLongerThanPrediction(t *testing.T) {
	client := New("http://engine:8000")
	if client.httpClient.Timeout != 5*time.Minute {
		t.Fatalf("prediction timeout = %s, want 5m", client.httpClient.Timeout)
	}
	if client.evaluationClient.Timeout != 15*time.Minute {
		t.Fatalf("evaluation timeout = %s, want 15m", client.evaluationClient.Timeout)
	}
}
