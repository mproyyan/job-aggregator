package dealls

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

//go:embed testdata/sample_page.json
var samplePageJSON []byte

func TestDeallsFetchPageFixture(t *testing.T) {
	var capturedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(samplePageJSON)
	}))
	defer srv.Close()

	c := New(WithBaseURL(srv.URL))
	if c.Name() != domain.PortalDealls {
		t.Fatalf("Name() = %q, want dealls", c.Name())
	}

	page, err := c.FetchPage(context.Background(), domain.SearchQuery{
		Keyword: "backend",
		Page:    1,
		Limit:   3,
	})
	if err != nil {
		t.Fatalf("FetchPage() error = %v", err)
	}

	if capturedPath == "" {
		t.Fatal("expected request to mock server")
	}
	if len(page.Jobs) != 3 {
		t.Fatalf("len(Jobs) = %d, want 3", len(page.Jobs))
	}
	if !page.HasMore || page.NextPage != 2 || page.TotalCount != 6 || page.Tier != 1 {
		t.Fatalf("pagination metadata unexpected: %+v", page)
	}

	first := page.Jobs[0]
	if first.SourceJobID != "6ab0fe7bf3e62a0013955b85" {
		t.Errorf("SourceJobID = %q", first.SourceJobID)
	}
	if first.Title != "Software Engineer (Backend) . NET" {
		t.Errorf("Title = %q", first.Title)
	}
	if first.CompanyName != "AmIT Global Solutions" {
		t.Errorf("CompanyName = %q", first.CompanyName)
	}
	if first.SalaryMin == nil || *first.SalaryMin != 8000000 || first.SalaryMax == nil || *first.SalaryMax != 12000000 {
		t.Errorf("Salary = (%v, %v)", first.SalaryMin, first.SalaryMax)
	}
	wantURL := "https://dealls.com/loker/software-engineer-backend-net~amit-global-solutions"
	if first.ApplyURL != wantURL {
		t.Errorf("ApplyURL = %q, want %q", first.ApplyURL, wantURL)
	}
	if first.PublishedAt == nil {
		t.Errorf("expected PublishedAt to parse")
	}
}

func TestDeallsErrorMapping(t *testing.T) {
	t.Run("rate limit 429", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		c := New(WithBaseURL(srv.URL))
		_, err := c.FetchPage(context.Background(), domain.SearchQuery{Keyword: "golang", Page: 1})
		var rl *connector.RateLimitError
		if !errors.As(err, &rl) {
			t.Fatalf("expected RateLimitError, got %v", err)
		}
		if rl.RetryAfter != 45*time.Second {
			t.Errorf("RetryAfter = %s, want 45s", rl.RetryAfter)
		}
	})

	t.Run("blocked 403", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}))
		defer srv.Close()

		c := New(WithBaseURL(srv.URL))
		_, err := c.FetchPage(context.Background(), domain.SearchQuery{Keyword: "golang", Page: 1})
		var bl *connector.BlockedError
		if !errors.As(err, &bl) {
			t.Fatalf("expected BlockedError, got %v", err)
		}
	})

	t.Run("drift invalid json", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>not json</html>"))
		}))
		defer srv.Close()

		c := New(WithBaseURL(srv.URL))
		_, err := c.FetchPage(context.Background(), domain.SearchQuery{Keyword: "golang", Page: 1})
		var dr *connector.DriftError
		if !errors.As(err, &dr) {
			t.Fatalf("expected DriftError, got %v", err)
		}
	})
}
