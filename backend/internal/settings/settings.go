// Package settings reads and writes the admin-editable configuration in the
// settings table. It is loaded fresh for every job, so a change in the admin
// panel applies to the next message without a restart.
//
// Config is the stored, admin-facing form (plain numbers and "HH:MM" strings);
// Settings is what the jobs use (durations, a parsed quiet-hours window).
// Every save goes through Validate, so jobs never see a value they can't use.
package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mukul98s/alcovia/backend/internal/schedule"
)

type QuietHoursConfig struct {
	Start    string `json:"start"`
	End      string `json:"end"`
	Timezone string `json:"timezone"`
}

// Config mirrors the settings table, one field per key.
type Config struct {
	ReminderIntervalMinutes     int              `json:"reminder_interval_minutes"`
	MaxReminders                int              `json:"max_reminders"`
	OnboardingLinkTTLHours      int              `json:"onboarding_link_ttl_hours"`
	PhoneChannels               []string         `json:"phone_channels"`
	QuietHours                  QuietHoursConfig `json:"quiet_hours"`
	StudyNudgeAt                string           `json:"study_nudge_at"`
	ParentNudgeDelayMinutes     int              `json:"parent_nudge_delay_minutes"`
	ParentNudgeAfterMissedDays  int              `json:"parent_nudge_after_missed_days"`
	InactivityEscalateAfterDays int              `json:"inactivity_escalate_after_days"`
	StuckAfterHours             int              `json:"stuck_after_hours"`
}

func Defaults() Config {
	return Config{
		ReminderIntervalMinutes:     240,
		MaxReminders:                4,
		OnboardingLinkTTLHours:      72,
		PhoneChannels:               []string{"whatsapp", "sms"},
		QuietHours:                  QuietHoursConfig{Start: "08:00", End: "20:00", Timezone: "Asia/Kolkata"},
		StudyNudgeAt:                "17:00",
		ParentNudgeDelayMinutes:     120,
		ParentNudgeAfterMissedDays:  2,
		InactivityEscalateAfterDays: 3,
		StuckAfterHours:             48,
	}
}

// keys maps each settings-table key to its Config field.
func (c *Config) keys() map[string]any {
	return map[string]any{
		"reminder_interval_minutes":      &c.ReminderIntervalMinutes,
		"max_reminders":                  &c.MaxReminders,
		"onboarding_link_ttl_hours":      &c.OnboardingLinkTTLHours,
		"phone_channels":                 &c.PhoneChannels,
		"quiet_hours":                    &c.QuietHours,
		"study_nudge_at":                 &c.StudyNudgeAt,
		"parent_nudge_delay_minutes":     &c.ParentNudgeDelayMinutes,
		"parent_nudge_after_missed_days": &c.ParentNudgeAfterMissedDays,
		"inactivity_escalate_after_days": &c.InactivityEscalateAfterDays,
		"stuck_after_hours":              &c.StuckAfterHours,
	}
}

var validChannels = []string{"whatsapp", "sms"}

// Validate returns every problem in plain language (empty means valid).
func (c Config) Validate() []string {
	var p []string
	between := func(v, lo, hi int, what string) {
		if v < lo || v > hi {
			p = append(p, fmt.Sprintf("%s must be between %d and %d.", what, lo, hi))
		}
	}
	between(c.ReminderIntervalMinutes, 15, 24*60, "Reminder interval (minutes)")
	between(c.MaxReminders, 1, 20, "Reminders before escalation")
	between(c.OnboardingLinkTTLHours, 1, 30*24, "Onboarding link validity (hours)")
	between(c.ParentNudgeDelayMinutes, 1, 12*60, "Parent nudge delay (minutes)")
	between(c.ParentNudgeAfterMissedDays, 0, 30, "Missed days before parent nudge")
	between(c.InactivityEscalateAfterDays, 0, 60, "Missed days before CRO escalation")
	between(c.StuckAfterHours, 1, 30*24, "Flag as stuck after (hours)")

	if len(c.PhoneChannels) == 0 {
		p = append(p, "Pick at least one phone channel.")
	}
	for i, ch := range c.PhoneChannels {
		if !slices.Contains(validChannels, ch) {
			p = append(p, fmt.Sprintf("Unknown phone channel %q.", ch))
		} else if slices.Index(c.PhoneChannels, ch) != i {
			p = append(p, fmt.Sprintf("Phone channel %q is listed twice.", ch))
		}
	}
	if _, err := schedule.Parse(c.QuietHours.Start, c.QuietHours.End, c.QuietHours.Timezone); err != nil {
		p = append(p, "Sending window: "+err.Error()+".")
	}
	if _, err := time.Parse("15:04", c.StudyNudgeAt); err != nil {
		p = append(p, fmt.Sprintf("Daily study nudge time %q must be HH:MM.", c.StudyNudgeAt))
	}
	return p
}

// Warnings are valid but probably unintended choices, shown to the admin.
func (c Config) Warnings() []string {
	var w []string
	qh, err1 := schedule.Parse(c.QuietHours.Start, c.QuietHours.End, c.QuietHours.Timezone)
	t, err2 := time.Parse("15:04", c.StudyNudgeAt)
	if err1 == nil && err2 == nil {
		m := t.Hour()*60 + t.Minute()
		if m < qh.StartMinute || m >= qh.EndMinute {
			w = append(w, "The daily study nudge time is outside the sending window, so nudges will go out when the window opens.")
		} else if m+c.ParentNudgeDelayMinutes >= qh.EndMinute {
			w = append(w, "The parent study nudge (nudge time + delay) falls after the sending window closes, so it will go out the next morning.")
		}
	}
	if c.InactivityEscalateAfterDays > 0 && c.ParentNudgeAfterMissedDays > c.InactivityEscalateAfterDays {
		w = append(w, "The CRO will be alerted before the parent is ever nudged.")
	}
	return w
}

type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// LoadConfig reads the stored configuration. Missing keys keep their default.
func LoadConfig(ctx context.Context, q Querier) (Config, error) {
	c := Defaults()
	rows, err := q.Query(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	fields := c.keys()
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return c, err
		}
		dst, ok := fields[k]
		if !ok {
			continue // retired key
		}
		if err := json.Unmarshal(v, dst); err != nil {
			return c, fmt.Errorf("setting %s: %w", k, err)
		}
	}
	return c, rows.Err()
}

// Load returns the settings jobs run with.
func Load(ctx context.Context, q Querier) (Settings, error) {
	c, err := LoadConfig(ctx, q)
	if err != nil {
		return Settings{}, err
	}
	return c.Settings()
}

// Save validates and writes every key. The caller passes a transaction so a
// save is all-or-nothing.
func Save(ctx context.Context, tx pgx.Tx, c Config, now time.Time) error {
	if p := c.Validate(); len(p) > 0 {
		return fmt.Errorf("invalid settings: %v", p)
	}
	for k, v := range c.keys() {
		enc, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, $3)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at
			WHERE settings.value IS DISTINCT FROM EXCLUDED.value`, k, enc, now); err != nil {
			return err
		}
	}
	return nil
}

type Settings struct {
	ReminderInterval time.Duration
	QuietHours       schedule.QuietHours
	// MaxReminders: after this many unanswered reminders, automated messages
	// to the parent stop and the student is escalated to their CRO.
	MaxReminders  int
	LinkTTL       time.Duration
	PhoneChannels []string

	// Stage 6 engagement ladder for the daily study log.
	StudyNudgeMinute        int // minutes after local midnight (quiet-hours timezone)
	ParentNudgeDelay        time.Duration
	ParentNudgeAfterMissed  int // 0: never nudge the parent
	InactivityEscalateAfter int // 0: never escalate

	StuckAfter time.Duration // needs-attention threshold for a stage
}

func (c Config) Settings() (Settings, error) {
	if p := c.Validate(); len(p) > 0 {
		return Settings{}, fmt.Errorf("stored settings are invalid: %v", p)
	}
	qh, _ := schedule.Parse(c.QuietHours.Start, c.QuietHours.End, c.QuietHours.Timezone)
	t, _ := time.Parse("15:04", c.StudyNudgeAt)
	return Settings{
		ReminderInterval:        time.Duration(c.ReminderIntervalMinutes) * time.Minute,
		QuietHours:              qh,
		MaxReminders:            c.MaxReminders,
		LinkTTL:                 time.Duration(c.OnboardingLinkTTLHours) * time.Hour,
		PhoneChannels:           c.PhoneChannels,
		StudyNudgeMinute:        t.Hour()*60 + t.Minute(),
		ParentNudgeDelay:        time.Duration(c.ParentNudgeDelayMinutes) * time.Minute,
		ParentNudgeAfterMissed:  c.ParentNudgeAfterMissedDays,
		InactivityEscalateAfter: c.InactivityEscalateAfterDays,
		StuckAfter:              time.Duration(c.StuckAfterHours) * time.Hour,
	}, nil
}
