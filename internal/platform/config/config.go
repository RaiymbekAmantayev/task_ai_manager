// Package config loads and validates runtime configuration from environment variables.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env             string
	BaseURL         string
	HTTPAddr        string
	DatabaseURL     string
	EncryptionKey   []byte
	EncryptionKeyID string
	SessionTTL      time.Duration
	CookieSecure    bool
	WebOwnerOnly    bool
	StaticDir       string
	DataDir         string
	LogLevel        string
	DefaultTimezone string

	TelegramEnabled  bool
	TelegramBotToken string
	TelegramAPIBase  string

	OwnerTelegramID int64
	OwnerName       string

	DockerProxyURL string

	AI AIConfig

	// Warnings collected while loading optional parts (AI) that must not stop startup.
	Warnings []string
}

type AIConfig struct {
	Enabled          bool
	Provider         string // mock | anthropic
	AnthropicAPIKey  string
	MonthlyBudgetUSD float64
	DailyBudgetUSD   float64
	DefaultModel     string
	ComplexModel     string
	DisabledReason   string
}

// Load reads configuration. Core settings are validated strictly (fail fast);
// AI settings never prevent startup: invalid AI config turns AI off with a warning (spec §1.3, §20.3).
func Load() (*Config, error) {
	c := &Config{
		Env:             env("APP_ENV", "development"),
		BaseURL:         strings.TrimRight(env("APP_BASE_URL", "http://localhost:8080"), "/"),
		HTTPAddr:        env("HTTP_ADDR", ":8080"),
		DatabaseURL:     os.Getenv("DATABASE_URL"),
		EncryptionKeyID: env("APP_ENCRYPTION_KEY_ID", "k1"),
		StaticDir:       os.Getenv("STATIC_DIR"),
		DataDir:         env("DATA_DIR", "./data"),
		LogLevel:        env("LOG_LEVEL", "info"),
		DefaultTimezone: env("DEFAULT_TIMEZONE", "Asia/Almaty"),
		TelegramAPIBase: env("TELEGRAM_API_BASE", "https://api.telegram.org"),
		OwnerName:       env("OWNER_NAME", "Owner"),
		DockerProxyURL:  os.Getenv("DOCKER_PROXY_URL"),
	}
	var errs []string

	if c.DatabaseURL == "" {
		errs = append(errs, "DATABASE_URL is required")
	}
	ttl, err := time.ParseDuration(env("SESSION_TTL", "168h"))
	if err != nil || ttl < time.Minute {
		errs = append(errs, "SESSION_TTL must be a duration >= 1m")
	}
	c.SessionTTL = ttl

	keyB64 := os.Getenv("APP_ENCRYPTION_KEY")
	if keyB64 == "" {
		errs = append(errs, "APP_ENCRYPTION_KEY is required (base64 of 32 random bytes)")
	} else {
		key, err := base64.StdEncoding.DecodeString(keyB64)
		if err != nil || len(key) != 32 {
			errs = append(errs, "APP_ENCRYPTION_KEY must be base64 of exactly 32 bytes")
		}
		c.EncryptionKey = key
	}

	c.WebOwnerOnly = envBool("WEB_OWNER_ONLY", true)
	c.CookieSecure = envBool("COOKIE_SECURE", strings.HasPrefix(c.BaseURL, "https://"))

	c.TelegramEnabled = envBool("TELEGRAM_ENABLED", false)
	c.TelegramBotToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	if c.TelegramEnabled && c.TelegramBotToken == "" {
		errs = append(errs, "TELEGRAM_BOT_TOKEN is required when TELEGRAM_ENABLED=true")
	}

	if v := os.Getenv("OWNER_TELEGRAM_ID"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			errs = append(errs, "OWNER_TELEGRAM_ID must be a positive integer")
		}
		c.OwnerTelegramID = id
	}

	c.AI = loadAI(&c.Warnings)

	if len(errs) > 0 {
		return nil, errors.New("invalid configuration: " + strings.Join(errs, "; "))
	}
	return c, nil
}

func loadAI(warnings *[]string) AIConfig {
	ai := AIConfig{
		Enabled:         envBool("AI_ENABLED", false),
		Provider:        strings.ToLower(env("AI_PROVIDER", "mock")),
		AnthropicAPIKey: os.Getenv("ANTHROPIC_API_KEY"),
		DefaultModel:    env("AI_DEFAULT_MODEL", "claude-sonnet-5"),
		ComplexModel:    env("AI_COMPLEX_MODEL", "claude-opus-4-8"),
	}
	ai.MonthlyBudgetUSD = envFloat("AI_MONTHLY_BUDGET_USD", 50)
	ai.DailyBudgetUSD = envFloat("AI_DAILY_BUDGET_USD", 0)
	warn := func(reason string) {
		ai.Enabled = false
		ai.DisabledReason = reason
		*warnings = append(*warnings, "AI disabled: "+reason)
	}
	if !ai.Enabled {
		ai.DisabledReason = "AI_ENABLED=false"
		return ai
	}
	switch ai.Provider {
	case "mock":
	case "anthropic":
		if ai.AnthropicAPIKey == "" {
			warn("AI_PROVIDER=anthropic but ANTHROPIC_API_KEY is empty")
		}
	default:
		warn(fmt.Sprintf("unknown AI_PROVIDER %q", ai.Provider))
	}
	if ai.MonthlyBudgetUSD < 0 {
		warn("AI_MONTHLY_BUDGET_USD must be >= 0")
	}
	return ai
}

func (c *Config) IsProduction() bool { return c.Env == "production" }

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(k)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}

func envFloat(k string, def float64) float64 {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return def
	}
	return f
}
