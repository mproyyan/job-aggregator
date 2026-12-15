package kalibrr

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mproyyan/job-aggregator/internal/connector"
	"github.com/mproyyan/job-aggregator/internal/domain"
)

const (
	defaultBaseURL   = "https://www.kalibrr.com"
	defaultPageSize  = 15
	defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var reNextData = regexp.MustCompile(`(?is)<script[^>]*id=["']__NEXT_DATA__["'][^>]*>(.*?)</script>`)

// Connector fetches job listings directly from Kalibrr's SSR __NEXT_DATA__ pages.
type Connector struct {
	baseURL    string
	httpClient *http.Client
}

// Option configures the Kalibrr connector.
type Option func(*Connector)

// WithBaseURL overrides the Kalibrr base URL (primarily for tests).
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

// New creates a new Kalibrr direct SSR connector.
func New(opts ...Option) *Connector {
	c := &Connector{
		baseURL: defaultBaseURL,
		httpClient: &http.Client{
			Timeout: 25 * time.Second,
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func (c *Connector) Name() string {
	return domain.PortalKalibrr
}

// FetchPage downloads a Kalibrr search page and extracts jobs from __NEXT_DATA__.
func (c *Connector) FetchPage(ctx context.Context, q domain.SearchQuery) (domain.RawJobPage, error) {
	page := q.Page
	if page < 1 {
		page = 1
	}

	endpoint := c.buildSearchURL(q.Keyword, page)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return domain.RawJobPage{}, fmt.Errorf("build kalibrr request: %w", err)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "id-ID,id;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return domain.RawJobPage{}, fmt.Errorf("execute kalibrr request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 12<<20))
	if err != nil {
		return domain.RawJobPage{}, fmt.Errorf("read kalibrr response: %w", err)
	}

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusTooManyRequests:
		return domain.RawJobPage{}, &connector.RateLimitError{
			Portal:     domain.PortalKalibrr,
			RetryAfter: connector.ParseRetryAfter(resp.Header.Get("Retry-After"), 2*time.Minute),
			Reason:     "http 429",
		}
	case http.StatusForbidden, http.StatusUnauthorized:
		return domain.RawJobPage{}, &connector.BlockedError{
			Portal: domain.PortalKalibrr,
			Reason: fmt.Sprintf("http %d", resp.StatusCode),
		}
	default:
		return domain.RawJobPage{}, fmt.Errorf("kalibrr unexpected http status %d", resp.StatusCode)
	}

	match := reNextData.FindSubmatch(body)
	if len(match) < 2 {
		return domain.RawJobPage{}, &connector.DriftError{
			Portal: domain.PortalKalibrr,
			Reason: "missing __NEXT_DATA__ script block",
		}
	}

	var nextPayload nextDataPayload
	if err := json.Unmarshal(match[1], &nextPayload); err != nil {
		return domain.RawJobPage{}, &connector.DriftError{
			Portal: domain.PortalKalibrr,
			Reason: "invalid __NEXT_DATA__ JSON",
			Err:    err,
		}
	}

	jobs := make([]domain.RawJob, 0, len(nextPayload.Props.PageProps.Jobs))
	for _, rawJob := range nextPayload.Props.PageProps.Jobs {
		var item kalibrrJob
		if err := json.Unmarshal(rawJob, &item); err != nil {
			return domain.RawJobPage{}, &connector.DriftError{
				Portal: domain.PortalKalibrr,
				Reason: "unexpected job item schema in __NEXT_DATA__",
				Err:    err,
			}
		}
		if item.ID == 0 || item.Name == "" {
			continue
		}
		jobs = append(jobs, mapJob(item, rawJob))
	}

	totalCount := nextPayload.Props.PageProps.Count
	hasMore := len(jobs) > 0 && page*defaultPageSize < totalCount
	nextPage := 0
	if hasMore {
		nextPage = page + 1
	}

	return domain.RawJobPage{
		Jobs:       jobs,
		HasMore:    hasMore,
		NextPage:   nextPage,
		TotalCount: totalCount,
		Tier:       1,
	}, nil
}

func (c *Connector) buildSearchURL(keyword string, page int) string {
	kw := strings.TrimSpace(strings.ToLower(keyword))
	if kw == "" {
		return fmt.Sprintf("%s/id-ID/home/all-jobs/p/%d", c.baseURL, page)
	}
	slug := strings.Join(strings.Fields(kw), "-")
	return fmt.Sprintf("%s/id-ID/home/te/%s/p/%d", c.baseURL, url.PathEscape(slug), page)
}

func mapJob(item kalibrrJob, raw json.RawMessage) domain.RawJob {
	companyName := strings.TrimSpace(item.CompanyName)
	if companyName == "" {
		companyName = strings.TrimSpace(item.Company.Name)
	}
	logo := strings.TrimSpace(item.Company.LogoSmall)
	if logo == "" {
		logo = strings.TrimSpace(item.CompanyInfo.Logo)
	}

	city := strings.TrimSpace(item.GoogleLocation.AddressComponents.City)
	if city == "" {
		city = strings.TrimSpace(item.GoogleLocation.AddressComponents.Region)
	}
	country := strings.TrimSpace(item.GoogleLocation.AddressComponents.Country)

	workMode := "onsite"
	if item.IsWorkFromHome {
		workMode = "remote"
	} else if item.IsHybrid {
		workMode = "hybrid"
	}

	var salMin, salMax *int64
	if item.BaseSalary != nil && *item.BaseSalary > 0 {
		v := int64(*item.BaseSalary)
		salMin = &v
	}
	if item.MaximumSalary != nil && *item.MaximumSalary > 0 {
		v := int64(*item.MaximumSalary)
		salMax = &v
	}

	pubAt := parseTimePtr(item.ActivationDate)
	if pubAt == nil {
		pubAt = parseTimePtr(item.CreatedAt)
	}
	endDate := parseTimePtr(item.ApplicationEndDate)

	return domain.RawJob{
		Source:             domain.PortalKalibrr,
		SourceJobID:        strconv.Itoa(item.ID),
		Title:              item.Name,
		CompanyName:        companyName,
		CompanyLogoURL:     logo,
		LocationRaw:        city,
		CountryRaw:         country,
		WorkModeRaw:        workMode,
		EmploymentTypeRaw:  item.Tenure,
		SalaryMin:          salMin,
		SalaryMax:          salMax,
		SalaryCurrency:     item.SalaryCurrency,
		SalaryInterval:     item.SalaryInterval,
		Description:        item.Description,
		ApplyURL:           buildApplyURL(item),
		PublishedAt:        pubAt,
		ApplicationEndDate: endDate,
		RawPayload:         raw,
	}
}

func buildApplyURL(item kalibrrJob) string {
	if item.Company.Code != "" && item.Slug != "" {
		return fmt.Sprintf("https://www.kalibrr.com/c/%s/jobs/%d/%s", item.Company.Code, item.ID, item.Slug)
	}
	if item.ApplyRedirectURL != "" {
		return item.ApplyRedirectURL
	}
	return fmt.Sprintf("https://www.kalibrr.com/id-ID/home/jobs/%d", item.ID)
}

func parseTimePtr(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return &t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return &t
	}
	return nil
}

type nextDataPayload struct {
	Props struct {
		PageProps struct {
			Count int               `json:"count"`
			Jobs  []json.RawMessage `json:"jobs"`
		} `json:"pageProps"`
	} `json:"props"`
}

type kalibrrJob struct {
	ID                 int      `json:"id"`
	Name               string   `json:"name"`
	Slug               string   `json:"slug"`
	Tenure             string   `json:"tenure"`
	BaseSalary         *float64 `json:"baseSalary"`
	MaximumSalary      *float64 `json:"maximumSalary"`
	SalaryCurrency     string   `json:"salaryCurrency"`
	SalaryInterval     string   `json:"salaryInterval"`
	IsHybrid           bool     `json:"isHybrid"`
	IsWorkFromHome     bool     `json:"isWorkFromHome"`
	ActivationDate     string   `json:"activationDate"`
	CreatedAt          string   `json:"createdAt"`
	ApplicationEndDate string   `json:"applicationEndDate"`
	Description        string   `json:"description"`
	CompanyName        string   `json:"companyName"`
	ApplyRedirectURL   string   `json:"applyRedirectUrl"`
	Company            struct {
		Code      string `json:"code"`
		Name      string `json:"name"`
		LogoSmall string `json:"logoSmall"`
	} `json:"company"`
	CompanyInfo struct {
		Logo string `json:"logo"`
	} `json:"companyInfo"`
	GoogleLocation struct {
		AddressComponents struct {
			City    string `json:"city"`
			Region  string `json:"region"`
			Country string `json:"country"`
		} `json:"addressComponents"`
	} `json:"googleLocation"`
}
