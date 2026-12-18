package settings

import (
	"strings"
	"testing"
)

func TestDefaultsAreValid(t *testing.T) {
	c := Defaults()
	if p := c.Validate(); len(p) > 0 {
		t.Fatalf("defaults invalid: %v", p)
	}
	if w := c.Warnings(); len(w) > 0 {
		t.Fatalf("defaults should not warn: %v", w)
	}
	s, err := c.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if s.StudyNudgeMinute != 17*60 || s.ReminderInterval.Hours() != 4 {
		t.Fatalf("unexpected conversion: %+v", s)
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]func(*Config){
		"interval":  func(c *Config) { c.ReminderIntervalMinutes = 5 },
		"reminders": func(c *Config) { c.MaxReminders = 0 },
		"window":    func(c *Config) { c.QuietHours.Start, c.QuietHours.End = "20:00", "08:00" },
		"timezone":  func(c *Config) { c.QuietHours.Timezone = "Mars/Base" },
		"time":      func(c *Config) { c.StudyNudgeAt = "5pm" },
		"no phone":  func(c *Config) { c.PhoneChannels = nil },
		"channel":   func(c *Config) { c.PhoneChannels = []string{"pigeon"} },
		"duplicate": func(c *Config) { c.PhoneChannels = []string{"sms", "sms"} },
	}
	for name, mutate := range cases {
		c := Defaults()
		mutate(&c)
		if p := c.Validate(); len(p) != 1 {
			t.Errorf("%s: want exactly 1 problem, got %v", name, p)
		}
		if _, err := c.Settings(); err == nil {
			t.Errorf("%s: Settings() accepted invalid config", name)
		}
	}
}

func TestWarnings(t *testing.T) {
	c := Defaults()
	c.StudyNudgeAt = "21:00"
	if w := c.Warnings(); len(w) != 1 || !strings.Contains(w[0], "outside the sending window") {
		t.Errorf("want outside-window warning, got %v", w)
	}
	c = Defaults()
	c.StudyNudgeAt = "19:00" // + 120 min = 21:00
	if w := c.Warnings(); len(w) != 1 || !strings.Contains(w[0], "next morning") {
		t.Errorf("want next-morning warning, got %v", w)
	}
}
