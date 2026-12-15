package normalizer

import (
	"html"
	"regexp"
	"strings"
	"unicode"

	"github.com/mproyyan/job-aggregator/internal/domain"
)

var (
	reNonAlnum       = regexp.MustCompile(`[^a-z0-9\s]+`)
	reMultiSpace     = regexp.MustCompile(`\s+`)
	reScriptStyleTag = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	reBlockBreakTag  = regexp.MustCompile(`(?i)<\s*/?\s*(br|p|div|li|h[1-6]|tr)\b[^>]*>`)
	reAnyHTMLTag     = regexp.MustCompile(`<[^>]+>`)
	reMultiNewline   = regexp.MustCompile(`\n{3,}`)
)

var companyNoiseTokens = map[string]struct{}{
	"pt":        {},
	"cv":        {},
	"tbk":       {},
	"persero":   {},
	"inc":       {},
	"ltd":       {},
	"llc":       {},
	"pte":       {},
	"sdn":       {},
	"bhd":       {},
	"gmbh":      {},
	"corp":      {},
	"co":        {},
	"indonesia": {},
	"id":        {},
}

type cityMapping struct {
	display    string
	normalized string
}

// cityAliases maps lowercase substrings/variants to canonical Indonesian city names.
// Ordered from most specific to least specific when substring matching is used.
var exactCityAliases = map[string]cityMapping{
	"south jakarta":        {display: "Jakarta Selatan", normalized: "jakarta selatan"},
	"south jakarta city":   {display: "Jakarta Selatan", normalized: "jakarta selatan"},
	"jakarta selatan":      {display: "Jakarta Selatan", normalized: "jakarta selatan"},
	"kota jakarta selatan": {display: "Jakarta Selatan", normalized: "jakarta selatan"},
	"jaksel":               {display: "Jakarta Selatan", normalized: "jakarta selatan"},

	"west jakarta":        {display: "Jakarta Barat", normalized: "jakarta barat"},
	"west jakarta city":   {display: "Jakarta Barat", normalized: "jakarta barat"},
	"jakarta barat":       {display: "Jakarta Barat", normalized: "jakarta barat"},
	"kota jakarta barat":  {display: "Jakarta Barat", normalized: "jakarta barat"},
	"jakbar":              {display: "Jakarta Barat", normalized: "jakarta barat"},

	"central jakarta":       {display: "Jakarta Pusat", normalized: "jakarta pusat"},
	"central jakarta city":  {display: "Jakarta Pusat", normalized: "jakarta pusat"},
	"jakarta pusat":         {display: "Jakarta Pusat", normalized: "jakarta pusat"},
	"kota jakarta pusat":    {display: "Jakarta Pusat", normalized: "jakarta pusat"},
	"jakpus":                {display: "Jakarta Pusat", normalized: "jakarta pusat"},

	"east jakarta":        {display: "Jakarta Timur", normalized: "jakarta timur"},
	"east jakarta city":   {display: "Jakarta Timur", normalized: "jakarta timur"},
	"jakarta timur":       {display: "Jakarta Timur", normalized: "jakarta timur"},
	"kota jakarta timur":  {display: "Jakarta Timur", normalized: "jakarta timur"},
	"jaktim":              {display: "Jakarta Timur", normalized: "jakarta timur"},

	"north jakarta":        {display: "Jakarta Utara", normalized: "jakarta utara"},
	"north jakarta city":   {display: "Jakarta Utara", normalized: "jakarta utara"},
	"jakarta utara":        {display: "Jakarta Utara", normalized: "jakarta utara"},
	"kota jakarta utara":   {display: "Jakarta Utara", normalized: "jakarta utara"},
	"jakut":                {display: "Jakarta Utara", normalized: "jakarta utara"},

	"jakarta":         {display: "Jakarta", normalized: "jakarta"},
	"dki jakarta":     {display: "Jakarta", normalized: "jakarta"},
	"jakarta raya":    {display: "Jakarta", normalized: "jakarta"},
	"greater jakarta": {display: "Jakarta", normalized: "jakarta"},
	"jabodetabek":     {display: "Jakarta", normalized: "jakarta"},

	"yogyakarta":    {display: "Yogyakarta", normalized: "yogyakarta"},
	"di yogyakarta": {display: "Yogyakarta", normalized: "yogyakarta"},
	"jogja":         {display: "Yogyakarta", normalized: "yogyakarta"},
	"sleman":        {display: "Yogyakarta", normalized: "yogyakarta"},

	"bandung":             {display: "Bandung", normalized: "bandung"},
	"kota bandung":        {display: "Bandung", normalized: "bandung"},
	"surabaya":            {display: "Surabaya", normalized: "surabaya"},
	"kota surabaya":       {display: "Surabaya", normalized: "surabaya"},
	"tangerang selatan":   {display: "Tangerang Selatan", normalized: "tangerang selatan"},
	"south tangerang":     {display: "Tangerang Selatan", normalized: "tangerang selatan"},
	"tangsel":             {display: "Tangerang Selatan", normalized: "tangerang selatan"},
	"bsd":                 {display: "Tangerang Selatan", normalized: "tangerang selatan"},
	"tangerang":           {display: "Tangerang", normalized: "tangerang"},
	"kota tangerang":      {display: "Tangerang", normalized: "tangerang"},
	"bekasi":              {display: "Bekasi", normalized: "bekasi"},
	"kota bekasi":         {display: "Bekasi", normalized: "bekasi"},
	"depok":               {display: "Depok", normalized: "depok"},
	"bogor":               {display: "Bogor", normalized: "bogor"},
	"semarang":            {display: "Semarang", normalized: "semarang"},
	"medan":               {display: "Medan", normalized: "medan"},
	"batam":               {display: "Batam", normalized: "batam"},
	"bali":                {display: "Bali", normalized: "bali"},
	"denpasar":            {display: "Bali", normalized: "bali"},
	"badung":              {display: "Bali", normalized: "bali"},
	"malang":              {display: "Malang", normalized: "malang"},
	"makassar":            {display: "Makassar", normalized: "makassar"},
	"palembang":           {display: "Palembang", normalized: "palembang"},
	"balikpapan":          {display: "Balikpapan", normalized: "balikpapan"},
	"pekanbaru":           {display: "Pekanbaru", normalized: "pekanbaru"},
	"remote":              {display: "Remote", normalized: "remote"},
}

var orderedCitySubstrings = []string{
	"south jakarta", "jakarta selatan", "jaksel",
	"west jakarta", "jakarta barat", "jakbar",
	"central jakarta", "jakarta pusat", "jakpus",
	"east jakarta", "jakarta timur", "jaktim",
	"north jakarta", "jakarta utara", "jakut",
	"tangerang selatan", "south tangerang", "tangsel",
	"tangerang", "bandung", "surabaya", "yogyakarta", "jogja",
	"bekasi", "depok", "bogor", "semarang", "medan", "batam",
	"denpasar", "badung", "bali", "malang", "makassar",
	"jakarta", "remote",
}

// Normalize transforms a portal-specific RawJob into a standardized NormalizedJob.
func Normalize(raw domain.RawJob) domain.NormalizedJob {
	title := collapseSpaces(raw.Title)
	company := collapseSpaces(raw.CompanyName)
	displayCity, normCity := NormalizeCity(raw.LocationRaw)
	country := collapseSpaces(raw.CountryRaw)
	if country == "" {
		country = "Indonesia"
	}

	salMin, salMax, salCur := NormalizeSalary(raw.SalaryMin, raw.SalaryMax, raw.SalaryCurrency, raw.SalaryInterval)

	workMode := NormalizeWorkMode(raw.WorkModeRaw)
	if workMode == domain.WorkModeUnknown && normCity == "remote" {
		workMode = domain.WorkModeRemote
	}

	return domain.NormalizedJob{
		Source:             strings.TrimSpace(raw.Source),
		SourceJobID:        strings.TrimSpace(raw.SourceJobID),
		Title:              title,
		TitleNormalized:    NormalizeTitle(title),
		CompanyName:        company,
		CompanyNormalized:  NormalizeCompany(company),
		CompanyLogoURL:     strings.TrimSpace(raw.CompanyLogoURL),
		City:               displayCity,
		CityNormalized:     normCity,
		Country:            country,
		WorkMode:           workMode,
		EmploymentType:     NormalizeEmploymentType(raw.EmploymentTypeRaw),
		SalaryMin:          salMin,
		SalaryMax:          salMax,
		SalaryCurrency:     salCur,
		Description:        CleanDescription(raw.Description),
		Skills:             normalizeSkills(raw.Skills),
		ApplyURL:           strings.TrimSpace(raw.ApplyURL),
		PublishedAt:        raw.PublishedAt,
		ApplicationEndDate: raw.ApplicationEndDate,
		RawPayload:         raw.RawPayload,
	}
}

// NormalizeCompany strips Indonesian/international legal suffixes and punctuation for fuzzy matching.
func NormalizeCompany(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return ""
	}
	s = reNonAlnum.ReplaceAllString(s, " ")
	fields := strings.Fields(s)
	kept := make([]string, 0, len(fields))
	for _, f := range fields {
		if _, isNoise := companyNoiseTokens[f]; isNoise {
			continue
		}
		kept = append(kept, f)
	}
	if len(kept) == 0 {
		// Fall back to alphanumeric collapsed name if everything was a noise token (rare edge case).
		return strings.Join(fields, " ")
	}
	return strings.Join(kept, " ")
}

// NormalizeTitle strips punctuation/brackets while keeping seniority and role tokens intact.
func NormalizeTitle(title string) string {
	s := strings.ToLower(strings.TrimSpace(title))
	if s == "" {
		return ""
	}
	s = reNonAlnum.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

// NormalizeCity maps raw city/location strings to canonical display name and lowercase key.
func NormalizeCity(raw string) (display string, normalized string) {
	cleaned := collapseSpaces(raw)
	if cleaned == "" {
		return "", ""
	}

	lower := strings.ToLower(cleaned)
	if m, ok := exactCityAliases[lower]; ok {
		return m.display, m.normalized
	}

	// Split comma-separated segments (e.g., "Kebayoran Baru, South Jakarta, DKI Jakarta")
	// and check exact match per segment first so specific districts win.
	segments := strings.Split(lower, ",")
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if m, ok := exactCityAliases[seg]; ok {
			return m.display, m.normalized
		}
	}

	for _, sub := range orderedCitySubstrings {
		if strings.Contains(lower, sub) {
			if m, ok := exactCityAliases[sub]; ok {
				return m.display, m.normalized
			}
		}
	}

	// Preserve cleaned city if unrecognized, stripping trailing ", Indonesia".
	firstSeg := strings.TrimSpace(strings.Split(cleaned, ",")[0])
	if firstSeg == "" {
		firstSeg = cleaned
	}
	return firstSeg, strings.ToLower(reMultiSpace.ReplaceAllString(reNonAlnum.ReplaceAllString(firstSeg, " "), " "))
}

// NormalizeWorkMode maps raw portal workplace labels to remote/hybrid/onsite/unknown.
func NormalizeWorkMode(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, " ", "")

	switch {
	case s == "":
		return domain.WorkModeUnknown
	case strings.Contains(s, "hybrid"):
		return domain.WorkModeHybrid
	case strings.Contains(s, "remote") || strings.Contains(s, "wfh") || strings.Contains(s, "workfromhome"):
		return domain.WorkModeRemote
	case strings.Contains(s, "onsite") || strings.Contains(s, "wfo") || strings.Contains(s, "inoffice") || strings.Contains(s, "office"):
		return domain.WorkModeOnsite
	default:
		return domain.WorkModeUnknown
	}
}

// NormalizeEmploymentType maps raw tenure/contract strings to canonical employment types.
func NormalizeEmploymentType(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, " ", "")

	switch {
	case s == "":
		return domain.EmploymentUnknown
	case strings.Contains(s, "fulltime") || strings.Contains(s, "permanent") || strings.Contains(s, "tetap"):
		return domain.EmploymentFullTime
	case strings.Contains(s, "parttime") || strings.Contains(s, "paruhwaktu"):
		return domain.EmploymentPartTime
	case strings.Contains(s, "contract") || strings.Contains(s, "kontrak"):
		return domain.EmploymentContract
	case strings.Contains(s, "intern") || strings.Contains(s, "magang"):
		return domain.EmploymentInternship
	case strings.Contains(s, "freelance") || strings.Contains(s, "project"):
		return domain.EmploymentFreelance
	default:
		return domain.EmploymentUnknown
	}
}

// NormalizeSalary standardizes currency (default IDR) and converts known intervals to monthly amounts.
func NormalizeSalary(minVal, maxVal *int64, currency, interval string) (*int64, *int64, string) {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" || cur == "RP" {
		cur = "IDR"
	}

	normVal := func(p *int64) *int64 {
		if p == nil || *p <= 0 {
			return nil
		}
		v := convertIntervalToMonthly(*p, interval)
		if v <= 0 {
			return nil
		}
		return &v
	}

	outMin := normVal(minVal)
	outMax := normVal(maxVal)

	if outMin != nil && outMax != nil && *outMin > *outMax {
		outMin, outMax = outMax, outMin
	}

	return outMin, outMax, cur
}

func convertIntervalToMonthly(amount int64, interval string) int64 {
	iv := strings.ToLower(strings.TrimSpace(interval))
	switch {
	case iv == "" || strings.Contains(iv, "month") || strings.Contains(iv, "bulan"):
		return amount
	case strings.Contains(iv, "year") || strings.Contains(iv, "annual") || strings.Contains(iv, "tahun"):
		return amount / 12
	case strings.Contains(iv, "week") || strings.Contains(iv, "minggu"):
		return amount * 4
	case strings.Contains(iv, "day") || strings.Contains(iv, "hari"):
		return amount * 22
	case strings.Contains(iv, "hour") || strings.Contains(iv, "jam"):
		return amount * 160
	default:
		return amount
	}
}

// CleanDescription removes HTML markup and normalizes whitespace.
func CleanDescription(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	s := reScriptStyleTag.ReplaceAllString(raw, " ")
	s = reBlockBreakTag.ReplaceAllString(s, "\n")
	s = reAnyHTMLTag.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)

	lines := strings.Split(s, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		c := strings.TrimSpace(reMultiSpace.ReplaceAllString(line, " "))
		if c != "" {
			cleaned = append(cleaned, c)
		}
	}
	out := strings.Join(cleaned, "\n")
	return reMultiNewline.ReplaceAllString(out, "\n\n")
}

func normalizeSkills(skills []string) []string {
	if len(skills) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(skills))
	out := make([]string, 0, len(skills))
	for _, sk := range skills {
		trimmed := collapseSpaces(sk)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func collapseSpaces(s string) string {
	return strings.TrimFunc(reMultiSpace.ReplaceAllString(strings.TrimSpace(s), " "), unicode.IsSpace)
}
