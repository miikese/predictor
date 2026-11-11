package httpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

var ErrQuotaExhausted = errors.New("provider request budget exhausted")

type Budget interface {
	Reserve(context.Context) error
	UpdateRemaining(context.Context, int) error
}

type Config struct {
	Headers        map[string]string
	RequestsPerMin int
	Timeout        time.Duration
	MaxAttempts    int
	Budget         Budget
}

type Client struct {
	httpClient  *http.Client
	headers     map[string]string
	limiter     *rate.Limiter
	maxAttempts int
	budget      Budget
	mu          sync.Mutex
	cache       map[string]cacheEntry
}

type cacheEntry struct {
	body      []byte
	headers   http.Header
	expiresAt time.Time
}

func New(cfg Config) *Client {
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	attempts := cfg.MaxAttempts
	if attempts == 0 {
		attempts = 3
	}
	var limiter *rate.Limiter
	if cfg.RequestsPerMin > 0 {
		limiter = rate.NewLimiter(rate.Every(time.Minute/time.Duration(cfg.RequestsPerMin)), 1)
	}
	return &Client{
		httpClient:  &http.Client{Timeout: timeout},
		headers:     cfg.Headers,
		limiter:     limiter,
		maxAttempts: attempts,
		budget:      cfg.Budget,
		cache:       make(map[string]cacheEntry),
	}
}

func (c *Client) Get(ctx context.Context, endpoint string, ttl time.Duration) ([]byte, http.Header, error) {
	if body, headers, ok := c.cached(endpoint); ok {
		return body, headers, nil
	}

	var lastErr error
	for attempt := 0; attempt < c.maxAttempts; attempt++ {
		if attempt > 0 {
			wait := backoff(attempt)
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(wait):
			}
		}
		if c.limiter != nil {
			if err := c.limiter.Wait(ctx); err != nil {
				return nil, nil, err
			}
		}
		if c.budget != nil {
			if err := c.budget.Reserve(ctx); err != nil {
				return nil, nil, err
			}
		}
		body, headers, status, err := c.request(ctx, endpoint)
		if err == nil && status >= 200 && status < 300 {
			c.captureRemaining(ctx, headers)
			c.store(endpoint, body, headers, ttl)
			return body, headers, nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("provider returned HTTP %d: %s", status, truncate(body, 300))
			if status != http.StatusTooManyRequests && status < 500 {
				break
			}
		}
	}
	return nil, nil, lastErr
}

func (c *Client) request(ctx context.Context, endpoint string) ([]byte, http.Header, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "BetPredictor/0.1")
	for key, value := range c.headers {
		req.Header.Set(key, value)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return nil, nil, resp.StatusCode, err
	}
	return body, resp.Header.Clone(), resp.StatusCode, nil
}

func (c *Client) captureRemaining(ctx context.Context, headers http.Header) {
	if c.budget == nil {
		return
	}
	for _, name := range []string{"X-RateLimit-Requests-Remaining", "X-Requests-Remaining", "X-Requests-Available-Minute"} {
		if value := headers.Get(name); value != "" {
			remaining, err := strconv.Atoi(value)
			if err == nil && remaining >= 0 {
				_ = c.budget.UpdateRemaining(ctx, remaining)
			}
			return
		}
	}
}

func (c *Client) cached(key string) ([]byte, http.Header, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.cache[key]
	if !ok || time.Now().After(entry.expiresAt) {
		delete(c.cache, key)
		return nil, nil, false
	}
	return append([]byte(nil), entry.body...), entry.headers.Clone(), true
}

func (c *Client) store(key string, body []byte, headers http.Header, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache[key] = cacheEntry{
		body:      append([]byte(nil), body...),
		headers:   headers.Clone(),
		expiresAt: time.Now().Add(ttl),
	}
}

func backoff(attempt int) time.Duration {
	base := time.Duration(1<<uint(attempt-1)) * 250 * time.Millisecond
	return base + time.Duration(rand.Intn(100))*time.Millisecond //nolint:gosec // jitter is not security-sensitive
}

func truncate(body []byte, limit int) string {
	if len(body) <= limit {
		return string(body)
	}
	return string(body[:limit])
}
