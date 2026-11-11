package httpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps []time.Duration
}

func newFakeClock(now time.Time) *fakeClock {
	return &fakeClock{now: now}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	c.mu.Lock()
	c.sleeps = append(c.sleeps, delay)
	c.now = c.now.Add(delay)
	c.mu.Unlock()
	return nil
}

func TestCachesSuccessfulResponse(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	client := New(Config{MaxAttempts: 1})
	for range 2 {
		if _, _, err := client.Get(context.Background(), server.URL, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected one network call, got %d", calls.Load())
	}
}

func TestRetriesServerFailure(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	client := New(Config{MaxAttempts: 2})
	if _, _, err := client.Get(context.Background(), server.URL, 0); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected retry, got %d calls", calls.Load())
	}
}

func TestHonorsRetryAfterWithoutCountingWaitAsFailure(t *testing.T) {
	clock := newFakeClock(time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC))
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "12")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	client := New(Config{RequestsPerMin: 10, MaxAttempts: 2, clock: clock})
	started := clock.Now()
	if _, _, err := client.Get(context.Background(), server.URL, 0); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected one retry after rate limiting, got %d calls", calls.Load())
	}
	if elapsed := clock.Now().Sub(started); elapsed < 12*time.Second {
		t.Fatalf("expected at least 12 seconds before retry, got %s", elapsed)
	}
}

func TestAvailableMinuteZeroWaitsForReportedReset(t *testing.T) {
	clock := newFakeClock(time.Date(2026, time.November, 11, 12, 0, 15, 0, time.UTC))
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("X-Requests-Available-Minute", "0")
			w.Header().Set("X-RequestCounter-Reset", "20")
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	client := New(Config{RequestsPerMin: 10, MaxAttempts: 1, clock: clock})
	started := clock.Now()
	if _, _, err := client.Get(context.Background(), server.URL+"/first", 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Get(context.Background(), server.URL+"/second", 0); err != nil {
		t.Fatal(err)
	}
	if elapsed := clock.Now().Sub(started); elapsed < 20*time.Second {
		t.Fatalf("expected reset header to pause requests for 20 seconds, got %s", elapsed)
	}
}

func TestNormalOperationStaysUnderFixedLimit(t *testing.T) {
	clock := newFakeClock(time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC))
	var mu sync.Mutex
	requestTimes := make([]time.Time, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		requestTimes = append(requestTimes, clock.Now())
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	client := New(Config{RequestsPerMin: 10, MaxAttempts: 1, clock: clock})
	for _, path := range []string{"/first", "/second"} {
		if _, _, err := client.Get(context.Background(), server.URL+path, 0); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requestTimes) != 2 {
		t.Fatalf("expected two requests, got %d", len(requestTimes))
	}
	if spacing := requestTimes[1].Sub(requestTimes[0]); spacing < 6*time.Second {
		t.Fatalf("expected at least six seconds between requests, got %s", spacing)
	}
}
