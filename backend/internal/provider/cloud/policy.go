// Package cloud provides shared HTTP transport, retry budgets, connection-level
// throttling, OAuth helpers, and sanitized request logging for cloud storage providers.
package cloud

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaxRetries is the maximum number of retry attempts allowed after the initial request.
const MaxRetries = 3

// maxRetryAfterSeconds caps numeric Retry-After headers to prevent int64 duration overflow.
const maxRetryAfterSeconds = 365 * 24 * 3600

// Clock abstracts wall time and context-aware sleeping for deterministic tests.
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

// RealClock implements Clock using the standard time package.
type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now().UTC() }

func (RealClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func defaultClock(c Clock) Clock {
	if c != nil {
		return c
	}
	return RealClock{}
}

// RetryBudget tracks total attempts (1 initial + up to MaxRetries retries) across
// outer HTTP requests and batch sub-request retries.
type RetryBudget struct {
	Used int
}

// Available reports whether another attempt is permitted under the budget.
func (b *RetryBudget) Available() bool {
	return b.Used < MaxRetries+1
}

// ConnectionCooldown coordinates throttling across all concurrent requests sharing
// one cached cloud driver. Concurrent responses can only extend the deadline.
type ConnectionCooldown struct {
	clock Clock
	mu    sync.Mutex
	until time.Time
}

// NewConnectionCooldown constructs a ConnectionCooldown using clock (defaults to RealClock).
func NewConnectionCooldown(clock Clock) *ConnectionCooldown {
	return &ConnectionCooldown{
		clock: defaultClock(clock),
	}
}

// Defer extends the cooldown deadline by at least delay from now.
func (c *ConnectionCooldown) Defer(delay time.Duration) {
	if delay <= 0 {
		return
	}
	deadline := c.clock.Now().Add(delay)
	c.mu.Lock()
	if deadline.After(c.until) {
		c.until = deadline
	}
	c.mu.Unlock()
}

// Wait blocks until the current cooldown deadline has passed or ctx is canceled.
// If another in-flight response extends the deadline while waiting, Wait loops and
// waits for the extended deadline.
func (c *ConnectionCooldown) Wait(ctx context.Context) error {
	for {
		c.mu.Lock()
		until := c.until
		c.mu.Unlock()
		remaining := until.Sub(c.clock.Now())
		if remaining <= 0 {
			return nil
		}
		if err := c.clock.Sleep(ctx, remaining); err != nil {
			return err
		}
	}
}

// BackoffDelay computes the deterministic exponential backoff min(2^attempt, 8) seconds.
func BackoffDelay(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	shift := min(attempt, 3)
	return time.Duration(1<<shift) * time.Second
}

// RetryAfterDelay parses an HTTP Retry-After header (delta-seconds or HTTP-date)
// and falls back to fallback when absent, malformed, or non-finite.
func RetryAfterDelay(value string, fallback time.Duration, now time.Time) time.Duration {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fallback
	}
	if secs, err := strconv.ParseFloat(trimmed, 64); err == nil {
		if math.IsNaN(secs) || math.IsInf(secs, 0) {
			return fallback
		}
		if secs <= 0 {
			return 0
		}
		if secs > maxRetryAfterSeconds {
			secs = maxRetryAfterSeconds
		}
		return time.Duration(secs * float64(time.Second))
	}
	if parsed, err := http.ParseTime(trimmed); err == nil {
		if delay := parsed.Sub(now); delay > 0 {
			return delay
		}
		return 0
	}
	if parsed, err := time.Parse(time.RFC1123Z, trimmed); err == nil {
		if delay := parsed.Sub(now); delay > 0 {
			return delay
		}
		return 0
	}
	return fallback
}

// PercentEncodeSegment encodes s matching RFC 3986 unreserved characters only
// (A-Z, a-z, 0-9, '-', '.', '_', '~'), equivalent to Python's urllib.parse.quote(s, safe="").
func PercentEncodeSegment(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	const hexDigits = "0123456789ABCDEF"
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0x0F])
		}
	}
	return b.String()
}
