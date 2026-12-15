package connector

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mproyyan/job-aggregator/internal/domain"
)

// Connector fetches a single search page of raw jobs from an external portal.
type Connector interface {
	Name() string
	FetchPage(ctx context.Context, q domain.SearchQuery) (domain.RawJobPage, error)
}

// RateLimitError indicates the portal or sidecar throttled requests and suggests a cooldown.
type RateLimitError struct {
	Portal     string
	RetryAfter time.Duration
	Reason     string
	Err        error
}

func (e *RateLimitError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("%s rate limited (%s): retry after %s", e.Portal, e.Reason, e.RetryAfter)
	}
	return fmt.Sprintf("%s rate limited: retry after %s", e.Portal, e.RetryAfter)
}

func (e *RateLimitError) Unwrap() error {
	return e.Err
}

// BlockedError indicates anti-bot challenge, WAF block, or missing authentication.
type BlockedError struct {
	Portal string
	Reason string
	Err    error
}

func (e *BlockedError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("%s blocked: %s", e.Portal, e.Reason)
	}
	return fmt.Sprintf("%s blocked by anti-bot or auth wall", e.Portal)
}

func (e *BlockedError) Unwrap() error {
	return e.Err
}

// DriftError indicates the upstream portal HTML/JSON structure changed unexpectedly.
type DriftError struct {
	Portal string
	Reason string
	Err    error
}

func (e *DriftError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("%s schema drift: %s", e.Portal, e.Reason)
	}
	return fmt.Sprintf("%s schema drift detected", e.Portal)
}

func (e *DriftError) Unwrap() error {
	return e.Err
}

// ParseRetryAfter parses an HTTP Retry-After header (seconds or HTTP date), returning fallback if absent.
func ParseRetryAfter(header string, fallback time.Duration) time.Duration {
	h := strings.TrimSpace(header)
	if h == "" {
		return fallback
	}
	if secs, err := strconv.Atoi(h); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if ts, err := http.ParseTime(h); err == nil {
		if d := time.Until(ts); d > 0 {
			return d
		}
	}
	return fallback
}
