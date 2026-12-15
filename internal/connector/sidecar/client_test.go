package sidecar

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mproyyan/job-aggregator/internal/connector"
)

func TestSidecarClientCallAndPendingPolling(t *testing.T) {
	var postCalls atomic.Int32
	var pollCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			_, _ = w.Write([]byte(`{"ok":true,"version":"0.7.0"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch r.URL.Path {
		case "/v1/call/glints/searchJobs":
			postCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":false,"class":"pending","job":"job-123","nextRequest":{"method":"GET","path":"/v1/jobs/job-123"}}`))
		case "/v1/jobs/job-123":
			n := pollCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				_, _ = w.Write([]byte(`{"ok":false,"class":"pending","job":"job-123"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"class":"ok","tier":2,"healed":true,"heal":{"strategy":"rescan","changes":["updated selector"]},"hasMore":true,"nextPage":2,"data":[{"id":"1","title":"Backend Engineer"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "test-secret")
	h, err := client.Health(context.Background())
	if err != nil || !h.Ok || h.Version != "0.7.0" {
		t.Fatalf("Health() = (%+v, %v)", h, err)
	}

	res, err := client.Call(context.Background(), "glints", "searchJobs", map[string]any{"keyword": "backend"})
	if err != nil {
		t.Fatalf("Call() error = %v", err)
	}
	if postCalls.Load() != 1 {
		t.Errorf("POST calls = %d, want 1 (must never re-POST on pending)", postCalls.Load())
	}
	if pollCalls.Load() != 2 {
		t.Errorf("poll calls = %d, want 2", pollCalls.Load())
	}
	if !res.Healed || res.Tier != 2 || res.NextPageString() != "2" {
		t.Errorf("unexpected response metadata: %+v", res)
	}
}

func TestSidecarClientErrorMapping(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		checkError func(t *testing.T, err error)
	}{
		{
			name:   "http 429 rate limit",
			status: http.StatusTooManyRequests,
			body:   `{"ok":false,"class":"rate","reason":"server busy","retryAfterMs":3500}`,
			checkError: func(t *testing.T, err error) {
				var rl *connector.RateLimitError
				if !errors.As(err, &rl) || rl.RetryAfter != 3500*time.Millisecond {
					t.Fatalf("expected RateLimitError(3500ms), got %v", err)
				}
			},
		},
		{
			name:   "class rate with retryAfterMs",
			status: http.StatusOK,
			body:   `{"ok":false,"class":"rate","reason":"cf rate","retryAfterMs":60000}`,
			checkError: func(t *testing.T, err error) {
				var rl *connector.RateLimitError
				if !errors.As(err, &rl) || rl.RetryAfter != time.Minute {
					t.Fatalf("expected RateLimitError(1m), got %v", err)
				}
			},
		},
		{
			name:   "class blocked",
			status: http.StatusOK,
			body:   `{"ok":false,"class":"blocked","reason":"turnstile"}`,
			checkError: func(t *testing.T, err error) {
				var bl *connector.BlockedError
				if !errors.As(err, &bl) {
					t.Fatalf("expected BlockedError, got %v", err)
				}
			},
		},
		{
			name:   "class drift",
			status: http.StatusOK,
			body:   `{"ok":false,"class":"drift","reason":"missing field"}`,
			checkError: func(t *testing.T, err error) {
				var dr *connector.DriftError
				if !errors.As(err, &dr) {
					t.Fatalf("expected DriftError, got %v", err)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			cl := NewClient(srv.URL, "secret")
			_, err := cl.Call(context.Background(), "jobstreet", "searchJobs", nil)
			tc.checkError(t, err)
		})
	}
}
