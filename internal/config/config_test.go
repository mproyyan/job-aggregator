package config

import (
	"slices"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("HTTP_ADDR", "")
	t.Setenv("PORT", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("SIDECAR_URL", "")
	t.Setenv("SIDECAR_TOKEN", "")
	t.Setenv("ALLOWED_ORIGINS", "")
	t.Setenv("CRAWL_TRIGGER_API_KEY", "")
	t.Setenv("SEED_KEYWORDS", "")
	t.Setenv("ENABLE_STARTUP_SEED", "")
	t.Setenv("MAX_PAGES_PER_SEED", "")
	t.Setenv("WATERMARK_THRESHOLD", "")
	t.Setenv("REAPER_STALE_HOURS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want :8080", cfg.HTTPAddr)
	}
	if cfg.SidecarURL != "http://api-anything-sidecar:8787" {
		t.Errorf("SidecarURL = %q, want default", cfg.SidecarURL)
	}
	if !cfg.EnableStartupSeed {
		t.Errorf("EnableStartupSeed = false, want true")
	}
	if cfg.MaxPagesPerSeed != 5 {
		t.Errorf("MaxPagesPerSeed = %d, want 5", cfg.MaxPagesPerSeed)
	}
	if cfg.WatermarkThreshold != 0.80 {
		t.Errorf("WatermarkThreshold = %v, want 0.80", cfg.WatermarkThreshold)
	}
	if cfg.ReaperStaleHours != 72 {
		t.Errorf("ReaperStaleHours = %d, want 72", cfg.ReaperStaleHours)
	}
	if !slices.Equal(cfg.SeedKeywords, DefaultTechKeywords) {
		t.Errorf("SeedKeywords = %v, want %v", cfg.SeedKeywords, DefaultTechKeywords)
	}
}

func TestLoadOverridesAndValidation(t *testing.T) {
	t.Setenv("HTTP_ADDR", ":9090")
	t.Setenv("SIDECAR_URL", "http://localhost:8787/")
	t.Setenv("SIDECAR_TOKEN", "secret")
	t.Setenv("SEED_KEYWORDS", "golang, backend, Golang, , devops")
	t.Setenv("ENABLE_STARTUP_SEED", "false")
	t.Setenv("MAX_PAGES_PER_SEED", "3")
	t.Setenv("WATERMARK_THRESHOLD", "0.75")
	t.Setenv("REAPER_STALE_HOURS", "48")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.HTTPAddr != ":9090" {
		t.Errorf("HTTPAddr = %q, want :9090", cfg.HTTPAddr)
	}
	if cfg.SidecarURL != "http://localhost:8787" {
		t.Errorf("SidecarURL = %q, want trailing slash trimmed", cfg.SidecarURL)
	}
	if cfg.EnableStartupSeed {
		t.Errorf("EnableStartupSeed = true, want false")
	}
	wantKeywords := []string{"golang", "backend", "devops"}
	if !slices.Equal(cfg.SeedKeywords, wantKeywords) {
		t.Errorf("SeedKeywords = %v, want %v", cfg.SeedKeywords, wantKeywords)
	}

	t.Setenv("WATERMARK_THRESHOLD", "1.5")
	if _, err := Load(); err == nil {
		t.Errorf("expected error for invalid WATERMARK_THRESHOLD, got nil")
	}
}

func TestLoadPortOriginsAndAPIKey(t *testing.T) {
	t.Setenv("HTTP_ADDR", "")
	t.Setenv("PORT", "18080")
	t.Setenv("ALLOWED_ORIGINS", "https://loker.example.com/, https://admin.example.com, https://loker.example.com")
	t.Setenv("CRAWL_TRIGGER_API_KEY", "  super-secret-key  ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.HTTPAddr != ":18080" {
		t.Errorf("HTTPAddr = %q, want :18080", cfg.HTTPAddr)
	}
	wantOrigins := []string{"https://loker.example.com", "https://admin.example.com"}
	if !slices.Equal(cfg.AllowedOrigins, wantOrigins) {
		t.Errorf("AllowedOrigins = %v, want %v", cfg.AllowedOrigins, wantOrigins)
	}
	if cfg.CrawlTriggerAPIKey != "super-secret-key" {
		t.Errorf("CrawlTriggerAPIKey = %q, want super-secret-key", cfg.CrawlTriggerAPIKey)
	}
}
