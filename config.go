package main

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"go.mau.fi/whatsmeow/types"
)

// Config holds every setting. All of them come from environment variables, see
// .env.example for the documentation of each one.
type Config struct {
	Groups          []types.JID // communities and/or groups to protect
	AllowedPrefixes []string    // digits only, e.g. "316"
	AllowedNumbers  map[string]bool
	DryRun          bool
	Block           bool
	RemoveHidden    bool // also remove members whose phone number is hidden
	CheckExisting   bool
	PairPhone       string
	DataDir         string
	HealthPort      int
	LogLevel        slog.Level
}

// Allowed reports whether a phone number (digits only, with country code) may stay.
func (c *Config) Allowed(phone string) bool {
	if c.AllowedNumbers[phone] {
		return true
	}
	for _, prefix := range c.AllowedPrefixes {
		if strings.HasPrefix(phone, prefix) {
			return true
		}
	}
	return false
}

// loadConfig reads the settings through getenv. An invalid value is an error,
// never a silent default: a typo must not make the bot remove the wrong people.
func loadConfig(getenv func(string) string) (*Config, error) {
	get := func(key, fallback string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return fallback
	}
	cfg := &Config{AllowedNumbers: map[string]bool{}, DataDir: get("DATA_DIR", "data")}

	for _, item := range split(get("PROTECTED_GROUPS", "")) {
		if !strings.Contains(item, "@") {
			item += "@" + types.GroupServer
		}
		jid, err := types.ParseJID(item)
		if err != nil || jid.Server != types.GroupServer || jid.User == "" {
			return nil, fmt.Errorf("PROTECTED_GROUPS: %q is not a group or community ID like 1203630000000000@g.us", item)
		}
		cfg.Groups = append(cfg.Groups, jid)
	}

	for _, item := range split(get("ALLOWED_PREFIXES", "+316")) {
		digits, err := normalizePhone(item)
		if err != nil {
			return nil, fmt.Errorf("ALLOWED_PREFIXES: %w", err)
		}
		cfg.AllowedPrefixes = append(cfg.AllowedPrefixes, digits)
	}
	if len(cfg.AllowedPrefixes) == 0 {
		return nil, fmt.Errorf("ALLOWED_PREFIXES: at least one prefix is needed")
	}
	for _, item := range split(get("ALLOWED_NUMBERS", "")) {
		digits, err := normalizePhone(item)
		if err != nil {
			return nil, fmt.Errorf("ALLOWED_NUMBERS: %w", err)
		}
		cfg.AllowedNumbers[digits] = true
	}

	for key, option := range map[string]struct {
		target   *bool
		fallback string
	}{
		"DRY_RUN":               {&cfg.DryRun, "true"},
		"BLOCK":                 {&cfg.Block, "true"},
		"REMOVE_HIDDEN_NUMBERS": {&cfg.RemoveHidden, "false"},
		"CHECK_EXISTING":        {&cfg.CheckExisting, "false"},
	} {
		value, err := strconv.ParseBool(get(key, option.fallback))
		if err != nil {
			return nil, fmt.Errorf("%s: use true or false", key)
		}
		*option.target = value
	}

	if phone := get("PAIR_PHONE", ""); phone != "" {
		digits, err := normalizePhone(phone)
		if err != nil {
			return nil, fmt.Errorf("PAIR_PHONE: %w", err)
		}
		cfg.PairPhone = digits
	}
	port, err := strconv.ParseUint(get("HEALTH_PORT", "8080"), 10, 16)
	if err != nil || port == 0 {
		return nil, fmt.Errorf("HEALTH_PORT: use a port number between 1 and 65535")
	}
	cfg.HealthPort = int(port)
	if err := cfg.LogLevel.UnmarshalText([]byte(get("LOG_LEVEL", "info"))); err != nil {
		return nil, fmt.Errorf("LOG_LEVEL: use debug, info, warn or error")
	}
	return cfg, nil
}

func split(list string) []string {
	var items []string
	for item := range strings.SplitSeq(list, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// normalizePhone turns "+31 6-1234" or "00316" into the bare digits WhatsApp
// uses. A national number such as "06" is refused: it would match nobody, and
// every member would then be removed.
func normalizePhone(s string) (string, error) {
	digits := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "").Replace(s)
	digits = strings.TrimPrefix(digits, "+")
	digits = strings.TrimPrefix(digits, "00")
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return "", fmt.Errorf("%q is not a phone number", s)
	}
	if digits[0] == '0' {
		return "", fmt.Errorf("%q needs a country code, for example +316", s)
	}
	return digits, nil
}
