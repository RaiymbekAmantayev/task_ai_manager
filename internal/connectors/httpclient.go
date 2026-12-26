package connectors

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const maxBody = 5 << 20

// readOnlyClient performs GET requests only (investigations are read-only by default, spec §14.7),
// with a per-connection rate limit, controlled retries (429/5xx, Retry-After) and sanitized evidence URLs.
type readOnlyClient struct {
	base      string
	token     string
	userAgent string
	extra     map[string]string
	http      *http.Client
	quota     func(ctx context.Context)
	// authParam, when set, sends the token as this query parameter instead of a Bearer header.
	authParam string
	// classify, when set, inspects every response and may turn it into an error (retry=true retries it).
	classify func(status int, body []byte) (err error, retry bool)

	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func newClient(cfg Config, extraHeaders map[string]string) *readOnlyClient {
	rate := cfg.RatePerSec
	if rate <= 0 {
		rate = 5
	}
	return &readOnlyClient{base: cfg.BaseURL, token: cfg.Token, userAgent: cfg.UserAgent, extra: extraHeaders,
		http:  &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		quota: cfg.QuotaCounter, interval: time.Duration(float64(time.Second) / rate)}
}

func (c *readOnlyClient) wait(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	at := c.next
	if at.Before(now) {
		at = now
	}
	c.next = at.Add(c.interval)
	c.mu.Unlock()
	if d := time.Until(at); d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// SanitizeURL removes credentials and secret-looking query parameters from a URL.
func SanitizeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "[unparseable url]"
	}
	u.User = nil
	q := u.Query()
	for k := range q {
		switch k {
		case "access_token", "token", "api_key", "apikey", "key", "secret", "client_secret", "code", "refresh_token", "authkey":
			q.Set(k, "[REDACTED]")
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// get fetches path (relative to base) and returns the raw response. 404 → ErrNotFound, 401 → ErrUnauthorized, 403 → ErrForbidden.
// The raw response is returned even on error status so it can be kept as evidence.
func (c *readOnlyClient) get(ctx context.Context, path string, query url.Values) (RawResponse, error) {
	full := c.base + path
	if c.authParam != "" && c.token != "" {
		q := url.Values{}
		for k, v := range query {
			q[k] = v
		}
		q.Set(c.authParam, c.token)
		query = q
	}
	if len(query) > 0 {
		full += "?" + query.Encode()
	}
	var last RawResponse
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if err := c.wait(ctx); err != nil {
			return last, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, full, nil)
		if err != nil {
			return last, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", c.userAgent)
		if c.token != "" && c.authParam == "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		for k, v := range c.extra {
			req.Header.Set(k, v)
		}
		if c.quota != nil {
			c.quota(ctx)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			lastErr = err
			if !sleepBackoff(ctx, attempt, "") {
				return last, ctx.Err()
			}
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		resp.Body.Close()
		last = RawResponse{Method: http.MethodGet, URL: SanitizeURL(full), Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"), Body: body, FetchedAt: time.Now().UTC()}
		if c.classify != nil {
			if cerr, retry := c.classify(resp.StatusCode, body); cerr != nil {
				if !retry {
					return last, cerr
				}
				lastErr = cerr
				if !sleepBackoff(ctx, attempt, resp.Header.Get("Retry-After")) {
					return last, ctx.Err()
				}
				continue
			}
		}
		switch {
		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
			lastErr = fmt.Errorf("provider returned HTTP %d", resp.StatusCode)
			if resp.StatusCode == http.StatusTooManyRequests {
				lastErr = ErrRateLimited
			}
			if !sleepBackoff(ctx, attempt, resp.Header.Get("Retry-After")) {
				return last, ctx.Err()
			}
			continue
		case resp.StatusCode == http.StatusNotFound:
			return last, ErrNotFound
		case resp.StatusCode == http.StatusUnauthorized:
			return last, ErrUnauthorized
		case resp.StatusCode == http.StatusForbidden:
			return last, ErrForbidden
		case resp.StatusCode >= 400:
			return last, fmt.Errorf("provider returned HTTP %d", resp.StatusCode)
		}
		return last, nil
	}
	return last, lastErr
}

func sleepBackoff(ctx context.Context, attempt int, retryAfter string) bool {
	d := time.Duration(1<<attempt) * 500 * time.Millisecond
	if s, err := strconv.Atoi(retryAfter); err == nil && s > 0 && s <= 60 {
		d = time.Duration(s) * time.Second
	}
	select {
	case <-time.After(d):
		return true
	case <-ctx.Done():
		return false
	}
}

func decode(r RawResponse) (map[string]any, error) {
	if len(r.Body) == 0 || r.Status == http.StatusNoContent {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(r.Body, &m); err != nil {
		return nil, fmt.Errorf("invalid JSON from provider: %w", err)
	}
	return m, nil
}
