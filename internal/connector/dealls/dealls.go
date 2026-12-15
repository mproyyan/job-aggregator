package dealls

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mproyyan/job-aggregator/internal/connector"
	"github.com/mproyyan/job-aggregator/internal/domain"
)

const (
	defaultBaseURL   = "https://api.sejutacita.id"
	defaultLimit     = 20
	defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// Connector fetches job listings directly from Dealls' public JSON API.
type Connector struct {
	baseURL    string
	httpClient *http.Client
}

// Option configures the Dealls connector.
type Option func(*Connector)

// WithBaseURL overrides the API base URL (primarily for tests).
func WithBaseURL(baseURL string) Option {
	return func(c *Connector) {
		c.baseURL = strings.TrimRight(baseURL, "/")
	}
}

// WithHTTPClient overrides the HTTP client.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Connector) {
		if client != nil {
			c.httpClient = client
		}
	}
}

// New creates a new Dealls direct connector.
func New(opts ...Option) *Connector {
	c := &Connector{
		baseURL: defaultBaseURL,
		httpClient: &http.Client{
			Timeout: 20 * time.Second,
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func (c *Connector) Name() string {
	return domain.PortalDealls
}

// FetchPage queries Dealls' explore-job endpoint for a single search page.
func (c *Connector) FetchPage(ctx context.Context, q domain.SearchQuery) (domain.RawJobPage, error) {
	page := q.Page
	if page < 1 {
		page = 1
	}
	limit := q.Limit
	if limit <= 0 || limit > 50 {
		limit = defaultLimit
	}

	params := url.Values{}
	params.Set("page", strconv.Itoa(page))
	params.Set("limit", strconv.Itoa(limit))
	params.Set("sortParam", "mostRelevant")
	params.Set("sortBy", "asc")
	params.Set("published", "true")
	params.Set("status", "active")
	if kw := strings.TrimSpace(q.Keyword); kw != "" {
		params.Set("search", kw)
	}

	endpoint := fmt.Sprintf("%s/v1/explore-job/job?%s", c.baseURL, params.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return domain.RawJobPage{}, fmt.Errorf("build dealls request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return domain.RawJobPage{}, fmt.Errorf("execute dealls request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return domain.RawJobPage{}, fmt.Errorf("read dealls response: %w", err)
	}

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusTooManyRequests:
		return domain.RawJobPage{}, &connector.RateLimitError{
			Portal:     domain.PortalDealls,
			RetryAfter: connector.ParseRetryAfter(resp.Header.Get("Retry-After"), 2*time.Minute),
			Reason:     "http 429",
		}
	case http.StatusForbidden, http.StatusUnauthorized:
		return domain.RawJobPage{}, &connector.BlockedError{
			Portal: domain.PortalDealls,
			Reason: fmt.Sprintf("http %d", resp.StatusCode),
		}
	default:
		return domain.RawJobPage{}, fmt.Errorf("dealls unexpected http status %d", resp.StatusCode)
	}

	var payload apiResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return domain.RawJobPage{}, &connector.DriftError{
			Portal: domain.PortalDealls,
			Reason: "invalid JSON response",
			Err:    err,
		}
	}
	if payload.Code != 0 && payload.Code != http.StatusOK {
		return domain.RawJobPage{}, &connector.DriftError{
			Portal: domain.PortalDealls,
			Reason: fmt.Sprintf("unexpected payload code %d", payload.Code),
		}
	}

	jobs := make([]domain.RawJob, 0, len(payload.Data.Docs))
	for _, rawDoc := range payload.Data.Docs {
		var doc docItem
		if err := json.Unmarshal(rawDoc, &doc); err != nil {
			return domain.RawJobPage{}, &connector.DriftError{
				Portal: domain.PortalDealls,
				Reason: "unexpected doc schema",
				Err:    err,
			}
		}
		if doc.ID == "" || doc.Role == "" {
			continue
		}
		jobs = append(jobs, mapDocToRawJob(doc, rawDoc))
	}

	hasMore := payload.Data.Page > 0 && payload.Data.TotalPages > 0 && payload.Data.Page < payload.Data.TotalPages
	nextPage := 0
	if hasMore {
		nextPage = page + 1
	}

	return domain.RawJobPage{
		Jobs:       jobs,
		HasMore:    hasMore,
		NextPage:   nextPage,
		TotalCount: payload.Data.TotalDocs,
		Tier:       1,
	}, nil
}

func mapDocToRawJob(doc docItem, raw json.RawMessage) domain.RawJob {
	var empType string
	if len(doc.EmploymentTypes) > 0 {
		empType = doc.EmploymentTypes[0]
	}

	var salMin, salMax *int64
	if doc.SalaryRange != nil {
		if doc.SalaryRange.Start != nil && *doc.SalaryRange.Start > 0 {
			v := *doc.SalaryRange.Start
			salMin = &v
		}
		if doc.SalaryRange.End != nil && *doc.SalaryRange.End > 0 {
			v := *doc.SalaryRange.End
			salMax = &v
		}
	}

	skills := make([]string, 0, len(doc.Skills))
	for _, sk := range doc.Skills {
		if sk.Name != "" {
			skills = append(skills, sk.Name)
		}
	}

	var pubAt *time.Time
	if doc.PublishedAt != "" {
		if t, err := time.Parse(time.RFC3339, doc.PublishedAt); err == nil {
			pubAt = &t
		}
	}

	applyURL := buildApplyURL(doc)

	return domain.RawJob{
		Source:            domain.PortalDealls,
		SourceJobID:       doc.ID,
		Title:             doc.Role,
		CompanyName:       doc.Company.Name,
		CompanyLogoURL:    doc.Company.LogoURL,
		LocationRaw:       doc.City.Name,
		CountryRaw:        doc.Country.Name,
		WorkModeRaw:       doc.WorkplaceType,
		EmploymentTypeRaw: empType,
		SalaryMin:         salMin,
		SalaryMax:         salMax,
		SalaryCurrency:    "IDR",
		SalaryInterval:    "month",
		Skills:            skills,
		ApplyURL:          applyURL,
		PublishedAt:       pubAt,
		RawPayload:        raw,
	}
}

func buildApplyURL(doc docItem) string {
	if doc.Slug != "" && doc.Company.Slug != "" {
		return fmt.Sprintf("https://dealls.com/loker/%s~%s", doc.Slug, doc.Company.Slug)
	}
	if doc.ExternalPlatformApplyURL != "" {
		return doc.ExternalPlatformApplyURL
	}
	if doc.Slug != "" {
		return fmt.Sprintf("https://dealls.com/loker/%s", doc.Slug)
	}
	return "https://dealls.com/loker"
}

type apiResponse struct {
	Code int `json:"code"`
	Data struct {
		Docs       []json.RawMessage `json:"docs"`
		TotalDocs  int               `json:"totalDocs"`
		TotalPages int               `json:"totalPages"`
		Page       int               `json:"page"`
	} `json:"data"`
}

type docItem struct {
	ID                       string   `json:"id"`
	Slug                     string   `json:"slug"`
	Role                     string   `json:"role"`
	EmploymentTypes          []string `json:"employmentTypes"`
	WorkplaceType            string   `json:"workplaceType"`
	PublishedAt              string   `json:"publishedAt"`
	ExternalPlatformApplyURL string   `json:"externalPlatformApplyUrl"`
	SalaryRange              *struct {
		Start *int64 `json:"start"`
		End   *int64 `json:"end"`
	} `json:"salaryRange"`
	Country struct {
		Name string `json:"name"`
	} `json:"country"`
	City struct {
		Name string `json:"name"`
	} `json:"city"`
	Company struct {
		Name    string `json:"name"`
		Slug    string `json:"slug"`
		LogoURL string `json:"logoUrl"`
	} `json:"company"`
	Skills []struct {
		Name string `json:"name"`
	} `json:"skills"`
}
