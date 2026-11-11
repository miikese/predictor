package httpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrQuotaExhausted = errors.New("provider request budget exhausted")

type StatusError struct {
	StatusCode int
	Body       string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("provider returned HTTP %d: %s", e.StatusCode, e.Body)
}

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
	clock          clock
}

type Client struct {
	httpClient      *http.Client
	headers         map[string]string
	requestInterval time.Duration
	maxAttempts     int
	budget          Budget
	clock           clock
	cacheMu         sync.Mutex
	cache           map[string]cacheEntry
	throttleMu      sync.Mutex
	nextRequestAt   time.Time
	blockedUntil    time.Time
}

type clock interface {
	Now() time.Time
	Sleep(context.Context, time.Duration) error
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) Sleep(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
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
	requestInterval := time.Duration(0)
	if cfg.RequestsPerMin > 0 {
		requestInterval = time.Minute / time.Duration(cfg.RequestsPerMin)
	}
	clock := cfg.clock
	if clock == nil {
		clock = realClock{}
	}
	return &Client{
		httpClient:      &http.Client{Timeout: timeout},
		headers:         cfg.Headers,
		requestInterval: requestInterval,
		maxAttempts:     attempts,
		budget:          cfg.Budget,
		clock:           clock,
		cache:           make(map[string]cacheEntry),
	}
}

func (c *Client) Get(ctx context.Context, endpoint string, ttl time.Duration) ([]byte, http.Header, error) {
	if body, headers, ok := c.cached(endpoint); ok {
		return body, headers, nil
	}

	var lastErr error
	failures := 0
	rateLimitResponses := 0
	for {
		if failures > 0 {
			if err := c.clock.Sleep(ctx, backoff(failures)); err != nil {
				return nil, nil, err
			}
		}
		if err := c.waitForTurn(ctx); err != nil {
			return nil, nil, err
		}
		if c.budget != nil {
			if err := c.budget.Reserve(ctx); err != nil {
				return nil, nil, err
			}
		}
		body, headers, status, err := c.request(ctx, endpoint)
		if err == nil {
			c.observeResponse(ctx, status, headers)
		}
		if err == nil && status >= 200 && status < 300 {
			c.store(endpoint, body, headers, ttl)
			return body, headers, nil
		}
		if err != nil {
			lastErr = err
			failures++
			if failures >= c.maxAttempts {
				break
			}
			continue
		}

		lastErr = &StatusError{StatusCode: status, Body: truncate(body, 300)}
		if status == http.StatusTooManyRequests {
			rateLimitResponses++
			if rateLimitResponses >= c.maxAttempts {
				break
			}
			if retryAfter(c.clock.Now(), headers) == 0 {
				c.blockFor(backoff(rateLimitResponses))
			}
			continue
		}
		if status < 500 {
			break
		}
		failures++
		if failures >= c.maxAttempts {
			break
		}
	}
	return nil, nil, lastErr
}

func (c *Client) waitForTurn(ctx context.Context) error {
	for {
		c.throttleMu.Lock()
		now := c.clock.Now()
		readyAt := c.nextRequestAt
		if c.blockedUntil.After(readyAt) {
			readyAt = c.blockedUntil
		}
		if !readyAt.After(now) {
			c.nextRequestAt = now.Add(c.requestInterval)
			c.throttleMu.Unlock()
			return nil
		}
		delay := readyAt.Sub(now)
		c.throttleMu.Unlock()
		if err := c.clock.Sleep(ctx, delay); err != nil {
			return err
		}
	}
}

const maxServerDelay = 5 * time.Minute

func (c *Client) observeResponse(ctx context.Context, status int, headers http.Header) {
	c.captureRemaining(ctx, headers)
	now := c.clock.Now()
	if status == http.StatusTooManyRequests {
		if delay := retryAfter(now, headers); delay > 0 {
			c.blockFor(delay)
		}
	}

	remaining, ok := headerInt(headers, "X-Requests-Available-Minute")
	if !ok || remaining > 1 {
		return
	}
	delay := resetDelay(now, headers)
	if delay == 0 {
		delay = now.Truncate(time.Minute).Add(time.Minute).Sub(now)
	}
	c.blockFor(delay)
}

func (c *Client) blockFor(delay time.Duration) {
	if delay <= 0 {
		return
	}
	if delay > maxServerDelay {
		delay = maxServerDelay
	}
	until := c.clock.Now().Add(delay)
	c.throttleMu.Lock()
	if until.After(c.blockedUntil) {
		c.blockedUntil = until
	}
	c.throttleMu.Unlock()
}

func retryAfter(now time.Time, headers http.Header) time.Duration {
	value := strings.TrimSpace(headers.Get("Retry-After"))
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		return cappedDelay(time.Duration(seconds) * time.Second)
	}
	if resetAt, err := http.ParseTime(value); err == nil {
		return cappedDelay(resetAt.Sub(now))
	}
	return 0
}

func resetDelay(now time.Time, headers http.Header) time.Duration {
	for _, name := range []string{"X-RequestCounter-Reset", "X-RateLimit-Reset", "RateLimit-Reset"} {
		value := strings.TrimSpace(headers.Get(name))
		if value == "" {
			continue
		}
		if number, err := strconv.ParseInt(value, 10, 64); err == nil {
			if number > now.Unix() {
				return cappedDelay(time.Unix(number, 0).Sub(now))
			}
			return cappedDelay(time.Duration(number) * time.Second)
		}
		if resetAt, err := http.ParseTime(value); err == nil {
			return cappedDelay(resetAt.Sub(now))
		}
	}
	return 0
}

func cappedDelay(delay time.Duration) time.Duration {
	if delay <= 0 {
		return 0
	}
	if delay > maxServerDelay {
		return maxServerDelay
	}
	return delay
}

func headerInt(headers http.Header, name string) (int, bool) {
	value := strings.TrimSpace(headers.Get(name))
	if value == "" {
		return 0, false
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 0 {
		return 0, false
	}
	return number, true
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
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	entry, ok := c.cache[key]
	if !ok || c.clock.Now().After(entry.expiresAt) {
		delete(c.cache, key)
		return nil, nil, false
	}
	return append([]byte(nil), entry.body...), entry.headers.Clone(), true
}

func (c *Client) store(key string, body []byte, headers http.Header, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	c.cache[key] = cacheEntry{
		body:      append([]byte(nil), body...),
		headers:   headers.Clone(),
		expiresAt: c.clock.Now().Add(ttl),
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
