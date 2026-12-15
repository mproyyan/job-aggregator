package kalibrr

import (
	"context"
	_ "embed"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mproyyan/job-aggregator/internal/connector"
	"github.com/mproyyan/job-aggregator/internal/domain"
)

//go:embed testdata/sample_page.html
var samplePageHTML []byte

func TestKalibrrFetchPageFixture(t *testing.T) {
	var capturedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.Path
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(samplePageHTML)
	}))
	defer srv.Close()

	c := New(WithBaseURL(srv.URL))
	if c.Name() != domain.PortalKalibrr {
		t.Fatalf("Name() = %q, want kalibrr", c.Name())
	}

	page, err := c.FetchPage(context.Background(), domain.SearchQuery{
		Keyword: "software engineer",
		Page:    1,
	})
	if err != nil {
		t.Fatalf("FetchPage() error = %v", err)
	}

	if capturedPath != "/id-ID/home/te/software-engineer/p/1" {
		t.Errorf("request path = %q, want /id-ID/home/te/software-engineer/p/1", capturedPath)
	}
	if len(page.Jobs) != 3 {
		t.Fatalf("len(Jobs) = %d, want 3", len(page.Jobs))
	}
	if !page.HasMore || page.NextPage != 2 || page.TotalCount != 283 || page.Tier != 1 {
		t.Fatalf("pagination metadata unexpected: %+v", page)
	}

	first := page.Jobs[0]
	if first.SourceJobID == "" || first.Title == "" || first.CompanyName == "" {
		t.Errorf("incomplete first job: %+v", first)
	}
	if first.ApplyURL == "" {
		t.Errorf("expected non-empty ApplyURL")
	}
	if first.PublishedAt == nil || first.ApplicationEndDate == nil {
		t.Errorf("expected PublishedAt and ApplicationEndDate to parse")
	}

	// Check third job in fixture has salary (6500000 IDR month)
	third := page.Jobs[2]
	if third.SalaryMax == nil || *third.SalaryMax != 6500000 || third.SalaryCurrency != "IDR" {
		t.Errorf("third job salary = (%v, %q), want (6500000, IDR)", third.SalaryMax, third.SalaryCurrency)
	}
}

func TestKalibrrErrorMapping(t *testing.T) {
	t.Run("missing __NEXT_DATA__ yields DriftError", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html><body>No data</body></html>"))
		}))
		defer srv.Close()

		c := New(WithBaseURL(srv.URL))
		_, err := c.FetchPage(context.Background(), domain.SearchQuery{Keyword: "golang", Page: 1})
		var dr *connector.DriftError
		if !errors.As(err, &dr) {
			t.Fatalf("expected DriftError, got %v", err)
		}
	})

	t.Run("429 yields RateLimitError", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		c := New(WithBaseURL(srv.URL))
		_, err := c.FetchPage(context.Background(), domain.SearchQuery{Keyword: "golang", Page: 1})
		var rl *connector.RateLimitError
		if !errors.As(err, &rl) || rl.RetryAfter != 30*time.Second {
			t.Fatalf("expected RateLimitError(30s), got %v", err)
		}
	})
}
