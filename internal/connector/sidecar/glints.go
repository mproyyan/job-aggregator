package sidecar

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/mproyyan/job-aggregator/internal/connector"
	"github.com/mproyyan/job-aggregator/internal/domain"
)

const glintsLogoPrefix = "https://images.glints.com/unsafe/glints-dashboard.oss-ap-southeast-1.aliyuncs.com/company-logo/"

var reNonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Caller abstracts SidecarClient.Call for unit testing.
type Caller interface {
	Call(ctx context.Context, site, op string, args map[string]any) (*CallResponse, error)
}

// GlintsConnector fetches Glints Indonesia job listings via api-anything serve.
type GlintsConnector struct {
	caller Caller
}

// NewGlintsConnector constructs a Glints connector backed by the sidecar client.
func NewGlintsConnector(caller Caller) *GlintsConnector {
	return &GlintsConnector{caller: caller}
}

func (g *GlintsConnector) Name() string {
	return domain.PortalGlints
}

// FetchPage calls glints/searchJobs for the given keyword.
// Logged-out Glints returns 403 NO_PERMISSION beyond page 1, so each keyword fetches page 1 (up to 30 jobs).
func (g *GlintsConnector) FetchPage(ctx context.Context, q domain.SearchQuery) (domain.RawJobPage, error) {
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		kw = "software engineer"
	}

	res, err := g.caller.Call(ctx, domain.PortalGlints, "searchJobs", map[string]any{
		"keyword": kw,
	})
	if err != nil {
		return domain.RawJobPage{}, err
	}

	var rawItems []json.RawMessage
	if len(res.Data) > 0 && string(res.Data) != "null" {
		if err := json.Unmarshal(res.Data, &rawItems); err != nil {
			return domain.RawJobPage{}, &connector.DriftError{
				Portal: domain.PortalGlints,
				Reason: "unexpected data array from sidecar",
				Err:    err,
			}
		}
	}

	jobs := make([]domain.RawJob, 0, len(rawItems))
	for _, rawItem := range rawItems {
		var item glintsItem
		if err := json.Unmarshal(rawItem, &item); err != nil {
			return domain.RawJobPage{}, &connector.DriftError{
				Portal: domain.PortalGlints,
				Reason: "unexpected glints item schema",
				Err:    err,
			}
		}
		if item.ID == "" || item.Title == "" {
			continue
		}
		jobs = append(jobs, mapGlintsItem(item, rawItem))
	}

	var healChanges []string
	if res.Heal != nil {
		healChanges = res.Heal.Changes
	}

	return domain.RawJobPage{
		Jobs:        jobs,
		HasMore:     false,
		NextPage:    0,
		TotalCount:  len(jobs),
		Tier:        res.Tier,
		Healed:      res.Healed,
		HealChanges: healChanges,
	}, nil
}

func mapGlintsItem(item glintsItem, raw json.RawMessage) domain.RawJob {
	city := strings.TrimSpace(item.ParentCity)
	if city == "" {
		city = strings.TrimSpace(item.Location)
	}

	logo := strings.TrimSpace(item.CompanyLogo)
	if logo != "" && !strings.HasPrefix(logo, "http://") && !strings.HasPrefix(logo, "https://") {
		logo = glintsLogoPrefix + strings.TrimLeft(logo, "/")
	}

	var salMin, salMax *int64
	var salCur, salInterval string
	if len(item.Salaries) > 0 {
		s := item.Salaries[0]
		if s.MinAmount != nil && *s.MinAmount > 0 {
			v := int64(*s.MinAmount)
			salMin = &v
		}
		if s.MaxAmount != nil && *s.MaxAmount > 0 {
			v := int64(*s.MaxAmount)
			salMax = &v
		}
		salCur = s.CurrencyCode
		salInterval = s.SalaryMode
	}

	skills := make([]string, 0, len(item.Skills))
	for _, sk := range item.Skills {
		if name := strings.TrimSpace(sk.Skill.Name); name != "" {
			skills = append(skills, name)
		}
	}

	pubAt := parseRFC3339Ptr(item.UpdatedAt)
	if pubAt == nil {
		pubAt = parseRFC3339Ptr(item.CreatedAt)
	}

	return domain.RawJob{
		Source:            domain.PortalGlints,
		SourceJobID:       item.ID,
		Title:             item.Title,
		CompanyName:       item.CompanyName,
		CompanyLogoURL:    logo,
		LocationRaw:       city,
		CountryRaw:        item.Country,
		WorkModeRaw:       item.WorkArrangement,
		EmploymentTypeRaw: item.Type,
		SalaryMin:         salMin,
		SalaryMax:         salMax,
		SalaryCurrency:    salCur,
		SalaryInterval:    salInterval,
		Skills:            skills,
		ApplyURL:          buildGlintsApplyURL(item.Title, item.ID),
		PublishedAt:       pubAt,
		RawPayload:        raw,
	}
}

func buildGlintsApplyURL(title, id string) string {
	slug := strings.Trim(reNonSlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if slug == "" {
		slug = "job"
	}
	return fmt.Sprintf("https://glints.com/id/opportunities/jobs/%s/%s", slug, id)
}

func parseRFC3339Ptr(raw string) *time.Time {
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

type glintsItem struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	CompanyName     string `json:"companyName"`
	CompanyLogo     string `json:"companyLogo"`
	Location        string `json:"location"`
	ParentCity      string `json:"parentCity"`
	Country         string `json:"country"`
	WorkArrangement string `json:"workArrangement"`
	Type            string `json:"type"`
	Salaries        []struct {
		CurrencyCode string   `json:"CurrencyCode"`
		MinAmount    *float64 `json:"minAmount"`
		MaxAmount    *float64 `json:"maxAmount"`
		SalaryMode   string   `json:"salaryMode"`
	} `json:"salaries"`
	Skills []struct {
		Skill struct {
			Name string `json:"name"`
		} `json:"skill"`
	} `json:"skills"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}
