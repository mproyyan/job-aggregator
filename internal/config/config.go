package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// DefaultTechKeywords defines the initial Phase 1 Indonesia Tech/IT crawl seed scope.
var DefaultTechKeywords = []string{
	"software engineer",
	"backend",
	"frontend",
	"fullstack",
	"golang",
	"mobile developer",
	"data engineer",
	"data analyst",
	"data scientist",
	"devops",
	"cloud engineer",
	"qa engineer",
	"product manager",
	"ui ux designer",
}

// Config holds runtime settings loaded from environment variables.
type Config struct {
	HTTPAddr           string
	DatabaseURL        string
	SidecarURL         string
	SidecarToken       string
	LogLevel           string
	SeedKeywords       []string
	EnableStartupSeed  bool
	MaxPagesPerSeed    int
	WatermarkThreshold float64
	ReaperStaleHours   int
}

// Load reads configuration from environment variables with safe local defaults.
func Load() (Config, error) {
	cfg := Config{
		HTTPAddr:           envOrDefault("HTTP_ADDR", ":8080"),
		DatabaseURL:        envOrDefault("DATABASE_URL", "postgres://jobagg:changeme_local_dev@localhost:5432/jobagg?sslmode=disable"),
		SidecarURL:         strings.TrimRight(envOrDefault("SIDECAR_URL", "http://api-anything-sidecar:8787"), "/"),
		SidecarToken:       os.Getenv("SIDECAR_TOKEN"),
		LogLevel:           strings.ToLower(envOrDefault("LOG_LEVEL", "info")),
		SeedKeywords:       parseKeywords(os.Getenv("SEED_KEYWORDS")),
		EnableStartupSeed:  true,
		MaxPagesPerSeed:    5,
		WatermarkThreshold: 0.80,
		ReaperStaleHours:   72,
	}

	if v := strings.TrimSpace(os.Getenv("ENABLE_STARTUP_SEED")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("parse ENABLE_STARTUP_SEED: %w", err)
		}
		cfg.EnableStartupSeed = b
	}

	if v := strings.TrimSpace(os.Getenv("MAX_PAGES_PER_SEED")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("invalid MAX_PAGES_PER_SEED %q: must be >= 1", v)
		}
		cfg.MaxPagesPerSeed = n
	}

	if v := strings.TrimSpace(os.Getenv("WATERMARK_THRESHOLD")); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f <= 0 || f > 1 {
			return Config{}, fmt.Errorf("invalid WATERMARK_THRESHOLD %q: must be in (0, 1]", v)
		}
		cfg.WatermarkThreshold = f
	}

	if v := strings.TrimSpace(os.Getenv("REAPER_STALE_HOURS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("invalid REAPER_STALE_HOURS %q: must be >= 1", v)
		}
		cfg.ReaperStaleHours = n
	}

	return cfg, nil
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parseKeywords(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		out := make([]string, len(DefaultTechKeywords))
		copy(out, DefaultTechKeywords)
		return out
	}

	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		kw := strings.TrimSpace(p)
		if kw == "" {
			continue
		}
		lower := strings.ToLower(kw)
		if _, ok := seen[lower]; ok {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, kw)
	}

	if len(out) == 0 {
		fallback := make([]string, len(DefaultTechKeywords))
		copy(fallback, DefaultTechKeywords)
		return fallback
	}
	return out
}
