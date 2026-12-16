package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"unicode/utf8"
)

// minSecretLength is the shortest shared secret LoadConfig accepts: it is the only
// gate in front of the provider key, and port 8099 is open to every add-on.
const (
	defaultDailyLimit = 300
	minSecretLength   = 16
)

// Config is the add-on's options file. The tags are the option names.
type Config struct {
	Provider     string `json:"provider"` // gemini, openai or custom; empty switches the add-on off
	APIKey       string `json:"api_key"`
	Model        string `json:"model"`
	BaseURL      string `json:"base_url"` // custom only
	SharedSecret string `json:"shared_secret"`
	DailyLimit   int    `json:"daily_limit"`
	ShowRequests bool   `json:"show_requests"` // the request page also shows the text of each call
}

// LoadConfig reads the Home Assistant options file. A missing or empty file,
// or one without a provider, is a valid "off" configuration. Errors name the
// option, never its value.
func LoadConfig(optionsFile string) (Config, error) {
	c := Config{DailyLimit: defaultDailyLimit}
	raw, err := os.ReadFile(optionsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("options file: %w", err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return c, nil
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return Config{}, fmt.Errorf("options file %s: %w", optionsFile, err)
	}
	// A key pasted with a trailing newline would break the Authorization header.
	for _, s := range []*string{&c.Provider, &c.APIKey, &c.Model, &c.BaseURL, &c.SharedSecret} {
		*s = strings.TrimSpace(*s)
	}
	switch {
	case c.DailyLimit < 0:
		return Config{}, errors.New("daily_limit must not be negative")
	case c.DailyLimit == 0:
		c.DailyLimit = defaultDailyLimit
	}
	if c.Provider != "" && c.SharedSecret == "" {
		return Config{}, errors.New("shared_secret is required when a provider is chosen: it must equal ai_secret in Saldo")
	}
	if c.Provider != "" && utf8.RuneCountInString(c.SharedSecret) < minSecretLength {
		return Config{}, fmt.Errorf("shared_secret must have at least %d characters: use a long random text, equal to ai_secret in Saldo", minSecretLength)
	}
	return c, nil
}

// Build returns the provider for the options, nil when none is chosen (the
// add-on is off). It is not called Provider because the struct has a field
// of that name. The errors name the option and never hold the key.
func (c Config) Build() (*Provider, error) {
	if c.Provider == "" {
		return nil, nil
	}
	p, err := Preset(c.Provider, c.APIKey, c.Model, c.BaseURL)
	if err != nil {
		return nil, err
	}
	// Only custom may go without a key: a LAN server needs none.
	if c.Provider != "custom" && c.APIKey == "" {
		return nil, errors.New("api_key is required for provider " + c.Provider)
	}
	// Plain http is fine on the local network, but off it the key and the row
	// text would cross the internet in clear. Preset already parsed this URL.
	if u, _ := url.Parse(p.BaseURL); p.LeavesNetwork && u.Scheme == "http" {
		return nil, errors.New("base_url must use https unless the server is on your local network")
	}
	return &p, nil
}

// String lists the options without the key, the secret or the base URL (which
// may hold a password), so a log line or %v of a Config is safe.
func (c Config) String() string {
	return fmt.Sprintf("provider=%q model=%q base_url=%s api_key=%s shared_secret=%s daily_limit=%d show_requests=%t",
		c.Provider, c.Model, set(c.BaseURL), set(c.APIKey), set(c.SharedSecret), c.DailyLimit, c.ShowRequests)
}

// GoString makes %#v safe too.
func (c Config) GoString() string { return c.String() }

func set(s string) string {
	if s == "" {
		return "unset"
	}
	return "set"
}
