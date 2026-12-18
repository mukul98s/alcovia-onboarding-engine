// Package config loads process-level configuration from environment variables.
// Business settings (reminder interval, quiet hours, ...) live in the database
// so admins can edit them; see the settings table.
package config

import "os"

type Config struct {
	DatabaseURL string
	Addr        string
	// PublicBaseURL is used to build links sent to parents/students (onboarding form, app).
	PublicBaseURL string
	// AppDownloadURL is the APK link sent once the parent form is completed.
	AppDownloadURL string
	// RazorpayWebhookSecret verifies webhook signatures.
	RazorpayWebhookSecret string
	// TokenSecret signs parent onboarding link tokens.
	TokenSecret string
}

func Load() Config {
	return Config{
		DatabaseURL:           env("DATABASE_URL", "postgres://alcovia:alcovia@localhost:5432/alcovia?sslmode=disable"),
		Addr:                  env("ADDR", ":8080"),
		PublicBaseURL:         env("PUBLIC_BASE_URL", "http://localhost:5173"),
		AppDownloadURL:        env("APP_DOWNLOAD_URL", "http://localhost:5173/app"),
		RazorpayWebhookSecret: env("RAZORPAY_WEBHOOK_SECRET", "dev-secret"),
		TokenSecret:           env("TOKEN_SECRET", "dev-token-secret"),
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
