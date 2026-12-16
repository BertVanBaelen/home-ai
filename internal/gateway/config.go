package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strings"
)

// Config is the add-on's options file. The tags are the option names; other
// keys (such as the shared_secret of 0.1.0-dev) are ignored.
type Config struct {
	Provider string   `json:"provider"` // gemini, openai or custom; empty switches the add-on off
	APIKey   string   `json:"api_key"`
	Model    string   `json:"model"`
	BaseURL  string   `json:"base_url"` // custom only
	Clients  []Client `json:"clients"`
}

// LoadConfig reads the Home Assistant options file. A missing or empty file,
// or one without a provider, is a valid "off" configuration; so is one without
// clients (nobody can call). Each client without a daily_limit gets 300. Errors
// name the option, never its value.
func LoadConfig(optionsFile string) (Config, error) {
	var c Config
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
	for _, s := range []*string{&c.Provider, &c.APIKey, &c.Model, &c.BaseURL} {
		*s = strings.TrimSpace(*s)
	}
	for i := range c.Clients {
		cl := &c.Clients[i]
		for _, s := range []*string{&cl.Name, &cl.Secret, &cl.Profile, &cl.Context} {
			*s = strings.TrimSpace(*s)
		}
		if cl.DailyLimit == 0 {
			cl.DailyLimit = defaultDailyLimit
		}
	}
	if err := validateClients(c.Clients); err != nil {
		return Config{}, err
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

// String lists the options without the key, the secrets or the base URL (which
// may hold a password), so a log line or %v of a Config is safe.
func (c Config) String() string {
	return fmt.Sprintf("provider=%q model=%q base_url=%s api_key=%s clients=%v",
		c.Provider, c.Model, set(c.BaseURL), set(c.APIKey), c.Clients)
}

// GoString makes %#v safe too.
func (c Config) GoString() string { return c.String() }

func set(s string) string {
	if s == "" {
		return "unset"
	}
	return "set"
}
