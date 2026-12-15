package normalizer

import (
	"slices"
	"testing"
	"time"

	"github.com/mproyyan/job-aggregator/internal/domain"
)

func int64Ptr(v int64) *int64 {
	return &v
}

func TestNormalizeCompany(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"PT. Prima Vista Solusi", "prima vista solusi"},
		{"PT DIKSHA TEKNOLOGI INDONESIA", "diksha teknologi"},
		{"TOG Indonesia", "tog"},
		{"AmIT Global Solutions Inc.", "amit global solutions"},
		{"PT Bank Central Asia Tbk.", "bank central asia"},
		{"Goto Peopleverse Pte. Ltd.", "goto peopleverse"},
	}

	for _, tc := range tests {
		if got := NormalizeCompany(tc.in); got != tc.want {
			t.Errorf("NormalizeCompany(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeCity(t *testing.T) {
	tests := []struct {
		in       string
		wantDisp string
		wantNorm string
	}{
		{"South Jakarta City", "Jakarta Selatan", "jakarta selatan"},
		{"Jakarta Timur", "Jakarta Timur", "jakarta timur"},
		{"Kebayoran Baru, South Jakarta, DKI Jakarta", "Jakarta Selatan", "jakarta selatan"},
		{"DI Yogyakarta", "Yogyakarta", "yogyakarta"},
		{"South Tangerang, Banten", "Tangerang Selatan", "tangerang selatan"},
		{"Denpasar, Bali", "Bali", "bali"},
		{"Bandung, Jawa Barat", "Bandung", "bandung"},
		{"", "", ""},
	}

	for _, tc := range tests {
		gotDisp, gotNorm := NormalizeCity(tc.in)
		if gotDisp != tc.wantDisp || gotNorm != tc.wantNorm {
			t.Errorf("NormalizeCity(%q) = (%q, %q), want (%q, %q)",
				tc.in, gotDisp, gotNorm, tc.wantDisp, tc.wantNorm)
		}
	}
}

func TestNormalizeWorkModeAndEmploymentType(t *testing.T) {
	workModes := []struct {
		in   string
		want string
	}{
		{"onSite", domain.WorkModeOnsite},
		{"Work From Home", domain.WorkModeRemote},
		{"Hybrid", domain.WorkModeHybrid},
		{"WFO", domain.WorkModeOnsite},
		{"", domain.WorkModeUnknown},
	}
	for _, tc := range workModes {
		if got := NormalizeWorkMode(tc.in); got != tc.want {
			t.Errorf("NormalizeWorkMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	empTypes := []struct {
		in   string
		want string
	}{
		{"fullTime", domain.EmploymentFullTime},
		{"Full time", domain.EmploymentFullTime},
		{"Contractual", domain.EmploymentContract},
		{"Part-time", domain.EmploymentPartTime},
		{"Internship", domain.EmploymentInternship},
		{"Freelance", domain.EmploymentFreelance},
		{"other", domain.EmploymentUnknown},
	}
	for _, tc := range empTypes {
		if got := NormalizeEmploymentType(tc.in); got != tc.want {
			t.Errorf("NormalizeEmploymentType(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeSalary(t *testing.T) {
	minVal, maxVal, cur := NormalizeSalary(int64Ptr(120_000_000), int64Ptr(180_000_000), "idr", "year")
	if cur != "IDR" || minVal == nil || *minVal != 10_000_000 || maxVal == nil || *maxVal != 15_000_000 {
		t.Fatalf("annual conversion failed: got (%v, %v, %q)", minVal, maxVal, cur)
	}

	// Reversed bounds get swapped, non-positive dropped
	minVal, maxVal, cur = NormalizeSalary(int64Ptr(15_000_000), int64Ptr(10_000_000), "Rp", "month")
	if cur != "IDR" || *minVal != 10_000_000 || *maxVal != 15_000_000 {
		t.Fatalf("swap failed: got (%v, %v, %q)", *minVal, *maxVal, cur)
	}

	minVal, maxVal, _ = NormalizeSalary(int64Ptr(0), int64Ptr(-1), "", "")
	if minVal != nil || maxVal != nil {
		t.Fatalf("expected nil for zero/negative salaries, got (%v, %v)", minVal, maxVal)
	}
}

func TestNormalizeFullJob(t *testing.T) {
	now := time.Now().UTC()
	raw := domain.RawJob{
		Source:            domain.PortalKalibrr,
		SourceJobID:       "276900",
		Title:             "  Senior Software Engineer (Golang)  ",
		CompanyName:       "PT DIKSHA TEKNOLOGI INDONESIA",
		LocationRaw:       "South Jakarta City",
		WorkModeRaw:       "Hybrid",
		EmploymentTypeRaw: "Contractual",
		SalaryMin:         int64Ptr(12_000_000),
		SalaryMax:         int64Ptr(20_000_000),
		SalaryCurrency:    "IDR",
		SalaryInterval:    "month",
		Description:       "<p>Job Description:</p><ol><li>Build APIs &amp; microservices</li></ol>",
		Skills:            []string{"Golang", "golang", " PostgreSQL ", ""},
		ApplyURL:          "https://www.kalibrr.com/c/pt-diksha-teknologi-indonesia/jobs/276900/senior-software-engineer",
		PublishedAt:       &now,
	}

	got := Normalize(raw)
	if got.TitleNormalized != "senior software engineer golang" {
		t.Errorf("TitleNormalized = %q", got.TitleNormalized)
	}
	if got.CompanyNormalized != "diksha teknologi" {
		t.Errorf("CompanyNormalized = %q", got.CompanyNormalized)
	}
	if got.City != "Jakarta Selatan" || got.CityNormalized != "jakarta selatan" {
		t.Errorf("City = (%q, %q)", got.City, got.CityNormalized)
	}
	if got.WorkMode != domain.WorkModeHybrid || got.EmploymentType != domain.EmploymentContract {
		t.Errorf("modes = (%q, %q)", got.WorkMode, got.EmploymentType)
	}
	if got.Description != "Job Description:\nBuild APIs & microservices" {
		t.Errorf("Description = %q", got.Description)
	}
	if !slices.Equal(got.Skills, []string{"Golang", "PostgreSQL"}) {
		t.Errorf("Skills = %v", got.Skills)
	}
}
