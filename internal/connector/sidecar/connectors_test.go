package sidecar

import (
	"context"
	_ "embed"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/mproyyan/job-aggregator/internal/domain"
)

//go:embed testdata/glints_response.json
var glintsResponseJSON []byte

//go:embed testdata/jobstreet_response.json
var jobstreetResponseJSON []byte

func TestGlintsConnectorFixture(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/call/glints/searchJobs" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(glintsResponseJSON)
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "token")
	glints := NewGlintsConnector(client)
	if glints.Name() != domain.PortalGlints {
		t.Fatalf("Name() = %q", glints.Name())
	}

	page, err := glints.FetchPage(context.Background(), domain.SearchQuery{Keyword: "backend", Page: 1})
	if err != nil {
		t.Fatalf("FetchPage() error = %v", err)
	}
	if len(page.Jobs) != 3 {
		t.Fatalf("len(Jobs) = %d, want 3", len(page.Jobs))
	}
	if page.HasMore {
		t.Errorf("expected HasMore=false for logged-out Glints")
	}
	if page.Tier != 3 {
		t.Errorf("Tier = %d, want 3", page.Tier)
	}

	first := page.Jobs[0]
	if first.SourceJobID != "482d0c1f-23b4-4288-afa3-47edb82878af" {
		t.Errorf("SourceJobID = %q", first.SourceJobID)
	}
	if first.LocationRaw != "Jakarta Selatan" {
		t.Errorf("LocationRaw = %q, want Jakarta Selatan", first.LocationRaw)
	}
	if first.SalaryMin == nil || *first.SalaryMin != 7000000 || first.SalaryMax == nil || *first.SalaryMax != 10000000 {
		t.Errorf("Salary = (%v, %v)", first.SalaryMin, first.SalaryMax)
	}
	if first.ApplyURL != "https://glints.com/id/opportunities/jobs/golang-backend/482d0c1f-23b4-4288-afa3-47edb82878af" {
		t.Errorf("ApplyURL = %q", first.ApplyURL)
	}

	third := page.Jobs[2]
	if !slices.Contains(third.Skills, "PostgreSQL") {
		t.Errorf("expected PostgreSQL in third job skills: %v", third.Skills)
	}
}

func TestJobStreetConnectorFixture(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/call/jobstreet/searchJobs" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jobstreetResponseJSON)
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "token")
	js := NewJobStreetConnector(client)
	if js.Name() != domain.PortalJobStreet {
		t.Fatalf("Name() = %q", js.Name())
	}

	page, err := js.FetchPage(context.Background(), domain.SearchQuery{Keyword: "software engineer", Page: 1})
	if err != nil {
		t.Fatalf("FetchPage() error = %v", err)
	}
	if len(page.Jobs) != 3 {
		t.Fatalf("len(Jobs) = %d, want 3", len(page.Jobs))
	}
	if !page.HasMore || page.NextPage != 2 || page.Tier != 2 {
		t.Errorf("unexpected page metadata: %+v", page)
	}

	first := page.Jobs[0]
	if first.SalaryMin == nil || *first.SalaryMin != 5400000 || first.SalaryMax == nil || *first.SalaryMax != 7000000 {
		t.Errorf("Salary = (%v, %v)", first.SalaryMin, first.SalaryMax)
	}
	if first.WorkModeRaw != "onsite" || first.EmploymentTypeRaw != "full_time" {
		t.Errorf("modes = (%q, %q)", first.WorkModeRaw, first.EmploymentTypeRaw)
	}
	if first.ApplyURL != "https://id.jobstreet.com/id/job/96332630" {
		t.Errorf("ApplyURL = %q", first.ApplyURL)
	}

	second := page.Jobs[1]
	if second.WorkModeRaw != "hybrid" {
		t.Errorf("second WorkModeRaw = %q, want hybrid", second.WorkModeRaw)
	}

	third := page.Jobs[2]
	if third.EmploymentTypeRaw != "contract" {
		t.Errorf("third EmploymentTypeRaw = %q, want contract", third.EmploymentTypeRaw)
	}
}

func TestParseJobStreetSalaryLabel(t *testing.T) {
	minVal, maxVal, cur, iv := parseJobStreetSalaryLabel("Rp\u00a010.000.000 – Rp\u00a015.000.000 per month")
	if cur != "IDR" || iv != "month" || *minVal != 10000000 || *maxVal != 15000000 {
		t.Errorf("got (%v, %v, %q, %q)", minVal, maxVal, cur, iv)
	}

	minVal, maxVal, cur, iv = parseJobStreetSalaryLabel("Rp 120.000.000 per year")
	if cur != "IDR" || iv != "year" || *minVal != 120000000 || *maxVal != 120000000 {
		t.Errorf("single value failed: (%v, %v, %q, %q)", minVal, maxVal, cur, iv)
	}
}
