package sidecar

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/mproyyan/job-aggregator/internal/connector"
	"github.com/mproyyan/job-aggregator/internal/domain"
)

var reSalaryNumbers = regexp.MustCompile(`\d[\d\.,]*`)

// JobStreetConnector fetches JobStreet Indonesia job listings via api-anything serve.
type JobStreetConnector struct {
	caller Caller
}

// NewJobStreetConnector constructs a JobStreet connector backed by the sidecar client.
func NewJobStreetConnector(caller Caller) *JobStreetConnector {
	return &JobStreetConnector{caller: caller}
}

func (j *JobStreetConnector) Name() string {
	return domain.PortalJobStreet
}

// FetchPage calls jobstreet/searchJobs for the given keyword and page.
func (j *JobStreetConnector) FetchPage(ctx context.Context, q domain.SearchQuery) (domain.RawJobPage, error) {
	page := q.Page
	if page < 1 {
		page = 1
	}
	kw := strings.TrimSpace(strings.ToLower(q.Keyword))
	if kw == "" {
		kw = "software-engineer"
	} else {
		kw = strings.Join(strings.Fields(kw), "-")
	}

	res, err := j.caller.Call(ctx, domain.PortalJobStreet, "searchJobs", map[string]any{
		"keyword": kw,
		"page":    strconv.Itoa(page),
	})
	if err != nil {
		return domain.RawJobPage{}, err
	}

	var rawItems []json.RawMessage
	if len(res.Data) > 0 && string(res.Data) != "null" {
		if err := json.Unmarshal(res.Data, &rawItems); err != nil {
			return domain.RawJobPage{}, &connector.DriftError{
				Portal: domain.PortalJobStreet,
				Reason: "unexpected data array from sidecar",
				Err:    err,
			}
		}
	}

	jobs := make([]domain.RawJob, 0, len(rawItems))
	for _, rawItem := range rawItems {
		var item jobstreetItem
		if err := json.Unmarshal(rawItem, &item); err != nil {
			return domain.RawJobPage{}, &connector.DriftError{
				Portal: domain.PortalJobStreet,
				Reason: "unexpected jobstreet item schema",
				Err:    err,
			}
		}
		if item.ID == "" || item.Title == "" {
			continue
		}
		jobs = append(jobs, mapJobStreetItem(item, rawItem))
	}

	hasMore := len(jobs) >= 20
	if res.HasMore != nil {
		hasMore = *res.HasMore && len(jobs) > 0
	}
	nextPage := 0
	if hasMore {
		nextPage = page + 1
	}

	var healChanges []string
	if res.Heal != nil {
		healChanges = res.Heal.Changes
	}

	return domain.RawJobPage{
		Jobs:        jobs,
		HasMore:     hasMore,
		NextPage:    nextPage,
		TotalCount:  len(jobs),
		Tier:        res.Tier,
		Healed:      res.Healed,
		HealChanges: healChanges,
	}, nil
}

func mapJobStreetItem(item jobstreetItem, raw json.RawMessage) domain.RawJob {
	company := strings.TrimSpace(item.CompanyName)
	if company == "" {
		company = strings.TrimSpace(item.AdvertiserName)
	}

	var locLabel, country string
	if len(item.Locations) > 0 {
		locLabel = item.Locations[0].Label
		if strings.EqualFold(item.Locations[0].CountryCode, "ID") {
			country = "Indonesia"
		} else {
			country = item.Locations[0].CountryCode
		}
	}

	var empType string
	if len(item.WorkTypes) > 0 {
		empType = mapJobStreetWorkType(item.WorkTypes[0])
	}

	var workMode string
	if len(item.WorkArrangements.Data) > 0 {
		workMode = mapJobStreetArrangement(item.WorkArrangements.Data[0].Label.Text)
	}

	salMin, salMax, salCur, salInterval := parseJobStreetSalaryLabel(item.SalaryLabel)

	descParts := make([]string, 0, 1+len(item.BulletPoints))
	if t := strings.TrimSpace(item.Teaser); t != "" {
		descParts = append(descParts, t)
	}
	for _, bp := range item.BulletPoints {
		if s := strings.TrimSpace(bp); s != "" {
			descParts = append(descParts, "- "+s)
		}
	}

	return domain.RawJob{
		Source:            domain.PortalJobStreet,
		SourceJobID:       item.ID,
		Title:             item.Title,
		CompanyName:       company,
		CompanyLogoURL:    item.CompanyLogo,
		LocationRaw:       locLabel,
		CountryRaw:        country,
		WorkModeRaw:       workMode,
		EmploymentTypeRaw: empType,
		SalaryMin:         salMin,
		SalaryMax:         salMax,
		SalaryCurrency:    salCur,
		SalaryInterval:    salInterval,
		Description:       strings.Join(descParts, "\n"),
		ApplyURL:          fmt.Sprintf("https://id.jobstreet.com/id/job/%s", item.ID),
		PublishedAt:       parseRFC3339Ptr(item.ListingDate),
		RawPayload:        raw,
	}
}

func mapJobStreetWorkType(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(s, "kontrak") || strings.Contains(s, "contract"):
		return "contract"
	case strings.Contains(s, "full"):
		return "full_time"
	case strings.Contains(s, "part") || strings.Contains(s, "paruh"):
		return "part_time"
	case strings.Contains(s, "magang") || strings.Contains(s, "intern"):
		return "internship"
	default:
		return raw
	}
}

func mapJobStreetArrangement(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(s, "hibrid") || strings.Contains(s, "hybrid"):
		return "hybrid"
	case strings.Contains(s, "jarak jauh") || strings.Contains(s, "remote") || strings.Contains(s, "wfh"):
		return "remote"
	case strings.Contains(s, "kantor") || strings.Contains(s, "onsite") || strings.Contains(s, "on-site"):
		return "onsite"
	default:
		return raw
	}
}

// parseJobStreetSalaryLabel parses strings like "Rp\u00a05.400.000 – Rp\u00a07.000.000 per month".
func parseJobStreetSalaryLabel(label string) (minVal, maxVal *int64, currency, interval string) {
	cleaned := strings.ReplaceAll(label, "\u00a0", " ")
	trimmed := strings.TrimSpace(cleaned)
	if trimmed == "" {
		return nil, nil, "", ""
	}

	lower := strings.ToLower(trimmed)
	currency = "IDR"
	if strings.Contains(lower, "usd") || strings.Contains(trimmed, "$") {
		currency = "USD"
	} else if strings.Contains(lower, "sgd") {
		currency = "SGD"
	}

	interval = "month"
	switch {
	case strings.Contains(lower, "year") || strings.Contains(lower, "tahun") || strings.Contains(lower, "annum"):
		interval = "year"
	case strings.Contains(lower, "day") || strings.Contains(lower, "hari"):
		interval = "day"
	case strings.Contains(lower, "hour") || strings.Contains(lower, "jam"):
		interval = "hour"
	}

	matches := reSalaryNumbers.FindAllString(trimmed, 2)
	var nums []int64
	for _, m := range matches {
		digits := strings.ReplaceAll(strings.ReplaceAll(m, ".", ""), ",", "")
		if v, err := strconv.ParseInt(digits, 10, 64); err == nil && v > 0 {
			nums = append(nums, v)
		}
	}

	if len(nums) == 1 {
		v := nums[0]
		return &v, &v, currency, interval
	}
	if len(nums) >= 2 {
		v1, v2 := nums[0], nums[1]
		if v1 > v2 {
			v1, v2 = v2, v1
		}
		return &v1, &v2, currency, interval
	}
	return nil, nil, "", ""
}

type jobstreetItem struct {
	ID               string   `json:"id"`
	Title            string   `json:"title"`
	CompanyName      string   `json:"companyName"`
	AdvertiserName   string   `json:"advertiserName"`
	CompanyLogo      string   `json:"companyLogo"`
	SalaryLabel      string   `json:"salaryLabel"`
	ListingDate      string   `json:"listingDate"`
	Teaser           string   `json:"teaser"`
	RoleID           string   `json:"roleId"`
	WorkTypes        []string `json:"workTypes"`
	BulletPoints     []string `json:"bulletPoints"`
	Locations        []struct {
		CountryCode string `json:"countryCode"`
		Label       string `json:"label"`
	} `json:"locations"`
	WorkArrangements struct {
		Data []struct {
			Label struct {
				Text string `json:"text"`
			} `json:"label"`
		} `json:"data"`
	} `json:"workArrangements"`
}
