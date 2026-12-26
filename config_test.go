package main

import (
	"strings"
	"testing"
)

func load(env map[string]string) (*Config, error) {
	return loadConfig(func(key string) string { return env[key] })
}

func TestDefaultsAreSafe(t *testing.T) {
	cfg, err := load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.DryRun || cfg.RemoveHidden || cfg.CheckExisting || len(cfg.Groups) != 0 {
		t.Errorf("unsafe defaults: %+v", cfg)
	}
}

func TestAllowed(t *testing.T) {
	cfg, err := load(map[string]string{"ALLOWED_PREFIXES": "+31 6, 0032", "ALLOWED_NUMBERS": "+49-1500000000"})
	if err != nil {
		t.Fatal(err)
	}
	for phone, want := range map[string]bool{
		"31600000000":   true,
		"32400000000":   true,
		"491500000000":  true,
		"4915000000001": false, // only the exact number
		"31200000000":   false, // Dutch landline
		"13160000000":   false, // contains 316, does not start with it
		"":              false,
	} {
		if got := cfg.Allowed(phone); got != want {
			t.Errorf("Allowed(%q) = %v, want %v", phone, got, want)
		}
	}
}

func TestInvalidSettingsAreRefused(t *testing.T) {
	for key, values := range map[string][]string{
		"PROTECTED_GROUPS":      {"31600000000@s.whatsapp.net", "@g.us"},
		"ALLOWED_PREFIXES":      {"06", "+31x", ",", "+"},
		"ALLOWED_NUMBERS":       {"0600000000", "someone"},
		"DRY_RUN":               {"flase", "nee"},
		"BLOCK":                 {"nope"},
		"REMOVE_HIDDEN_NUMBERS": {"2"},
		"CHECK_EXISTING":        {"ja"},
		"PAIR_PHONE":            {"0600000000"},
		"HEALTH_PORT":           {"0", "70000", "http"},
		"LOG_LEVEL":             {"loud"},
	} {
		for _, value := range values {
			if _, err := load(map[string]string{key: value}); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s=%q: error = %v, want one that names the setting", key, value, err)
			}
		}
	}
}
