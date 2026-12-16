package gateway

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeOptions writes an options file and returns its path.
func writeOptions(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "options.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadConfig(t *testing.T) {
	t.Run("missing file is off", func(t *testing.T) {
		c, err := LoadConfig(filepath.Join(t.TempDir(), "nope.json"))
		if err != nil || c.Provider != "" || c.DailyLimit != 300 {
			t.Fatalf("got %v, %v", c, err)
		}
	})
	t.Run("empty file and no provider are off", func(t *testing.T) {
		for _, body := range []string{"", " \n", "{}", `{"provider":"","api_key":null,"shared_secret":""}`} {
			c, err := LoadConfig(writeOptions(t, body))
			if err != nil || c.Provider != "" || c.DailyLimit != 300 {
				t.Errorf("%q: got %v, %v", body, c, err)
			}
		}
	})
	t.Run("all keys, trimmed, other keys ignored", func(t *testing.T) {
		c, err := LoadConfig(writeOptions(t, `{"provider":"custom","api_key":" `+testKey+`\n","model":"qwen","base_url":"http://ollama:11434/v1",`+
			`"shared_secret":"`+testSecret+`","daily_limit":50,"added_by_home_assistant":true}`))
		want := Config{Provider: "custom", APIKey: testKey, Model: "qwen", BaseURL: "http://ollama:11434/v1", SharedSecret: testSecret, DailyLimit: 50}
		if err != nil || c != want {
			t.Fatalf("got %+v, %v", c, err)
		}
	})
	t.Run("show_requests is off unless it is true", func(t *testing.T) {
		for body, want := range map[string]bool{
			`{}`:                                   false,
			`{"show_requests":false}`:              false,
			`{"show_requests":null}`:               false, // an optional bool that was never set
			`{"show_requests":true}`:               true,
			`{"provider":"","show_requests":true}`: true, // the page also works while the add-on is off
		} {
			c, err := LoadConfig(writeOptions(t, body))
			if err != nil || c.ShowRequests != want {
				t.Errorf("%s: ShowRequests = %v, %v; want %v", body, c.ShowRequests, err, want)
			}
		}
		// Anything but a bool is a broken file, and the error does not repeat the value.
		_, err := LoadConfig(writeOptions(t, `{"show_requests":"Bakkerij Jan"}`))
		if err == nil || strings.Contains(err.Error(), "Bakkerij") {
			t.Errorf("a text for show_requests: err = %v", err)
		}
	})
	t.Run("limit defaults to 300", func(t *testing.T) {
		c, err := LoadConfig(writeOptions(t, `{"provider":"gemini","shared_secret":"`+testSecret+`"}`))
		if err != nil || c.DailyLimit != 300 {
			t.Fatalf("got %+v, %v", c, err)
		}
	})
	t.Run("a negative limit is refused", func(t *testing.T) {
		_, err := LoadConfig(writeOptions(t, `{"daily_limit":-1}`))
		if err == nil || !strings.Contains(err.Error(), "daily_limit") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("provider without secret names the option", func(t *testing.T) {
		_, err := LoadConfig(writeOptions(t, `{"provider":"gemini","api_key":"`+testKey+`","shared_secret":"  "}`))
		if err == nil || !strings.Contains(err.Error(), "shared_secret") || strings.Contains(err.Error(), testKey) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a short secret is refused, 16 characters are enough", func(t *testing.T) {
		const short, enough = "abcdefghijklmno", "abcdefghijklmnop" // 15 and 16 characters
		for _, body := range []string{
			`{"provider":"gemini","api_key":"` + testKey + `","shared_secret":"` + short + `"}`,
			`{"provider":"gemini","api_key":"` + testKey + `","shared_secret":"  ` + short + ` \n"}`, // the padding does not count
			`{"provider":"custom","shared_secret":"ééééééééééééééé"}`,                                // 15 characters, 30 bytes
		} {
			_, err := LoadConfig(writeOptions(t, body))
			if err == nil || !strings.Contains(err.Error(), "shared_secret") || !strings.Contains(err.Error(), "16") ||
				strings.Contains(err.Error(), short) || strings.Contains(err.Error(), testKey) {
				t.Errorf("%q: err = %v", body, err)
			}
		}
		for _, body := range []string{
			`{"provider":"gemini","shared_secret":"` + enough + `"}`,
			`{"provider":"gemini","shared_secret":"  ` + enough + `\n"}`,
			`{"shared_secret":"s"}`, // no provider: off, the secret is not looked at
		} {
			if _, err := LoadConfig(writeOptions(t, body)); err != nil {
				t.Errorf("%q: err = %v", body, err)
			}
		}
	})
	t.Run("a broken file is an error without its text", func(t *testing.T) {
		for _, body := range []string{`{"api_key":"` + testKey + `","daily_limit":"many"}`, `{"api_key":"` + testKey + `",`, `[1]`} {
			_, err := LoadConfig(writeOptions(t, body))
			if err == nil || strings.Contains(err.Error(), testKey) {
				t.Errorf("%q: err = %v", body, err)
			}
		}
	})
	t.Run("an unreadable path is an error", func(t *testing.T) {
		if _, err := LoadConfig(t.TempDir()); err == nil {
			t.Fatal("a directory was read as options")
		}
	})
}

func TestConfigStringHidesSecrets(t *testing.T) {
	c := Config{Provider: "custom", APIKey: testKey, Model: "qwen", BaseURL: "http://user:hunter2@ollama/v1", SharedSecret: testSecret, DailyLimit: 300}
	for _, got := range []string{c.String(), fmt.Sprint(c), fmt.Sprintf("%v %+v %s %#v", c, c, c, c), fmt.Sprint(&c)} {
		for _, secret := range []string{testKey, testSecret, "hunter2"} {
			if strings.Contains(got, secret) {
				t.Errorf("%q leaks %q", got, secret)
			}
		}
	}
	if s := c.String(); !strings.Contains(s, "custom") || !strings.Contains(s, "qwen") || !strings.Contains(s, "300") || !strings.Contains(s, "show_requests=false") {
		t.Errorf("String() = %q, want provider, model, limit and show_requests", s)
	}
}

func TestConfigBuild(t *testing.T) {
	cases := []struct {
		name    string
		c       Config
		wantErr string // "" means success; "off" means success with a nil provider
		leaves  bool
	}{
		{name: "no provider is off", c: Config{APIKey: testKey}, wantErr: "off"},
		{name: "gemini", c: Config{Provider: "gemini", APIKey: testKey, Model: "m"}, leaves: true},
		{name: "openai", c: Config{Provider: "openai", APIKey: testKey, Model: "m"}, leaves: true},
		{name: "gemini needs a key", c: Config{Provider: "gemini", Model: "m"}, wantErr: "api_key"},
		{name: "openai needs a key", c: Config{Provider: "openai", Model: "m"}, wantErr: "api_key"},
		{name: "a model is required", c: Config{Provider: "gemini", APIKey: testKey}, wantErr: "model"},
		{name: "unknown provider", c: Config{Provider: "claude", APIKey: testKey, Model: "m"}, wantErr: "provider"},
		{name: "custom needs no key on the LAN", c: Config{Provider: "custom", Model: "m", BaseURL: "http://192.168.1.20:11434/v1"}},
		{name: "custom http single-label name", c: Config{Provider: "custom", Model: "m", BaseURL: "http://ollama:11434/v1"}},
		{name: "custom http .local name", c: Config{Provider: "custom", Model: "m", BaseURL: "http://nas.local/v1"}},
		{name: "custom http loopback", c: Config{Provider: "custom", Model: "m", BaseURL: "http://127.0.0.1:8000/v1"}},
		{name: "custom https on the internet", c: Config{Provider: "custom", APIKey: testKey, Model: "m", BaseURL: "https://llm.example.com/v1"}, leaves: true},
		{name: "custom plain http on the internet", c: Config{Provider: "custom", APIKey: testKey, Model: "m", BaseURL: "http://llm.example.com/v1"}, wantErr: "base_url"},
		{name: "custom plain http public IP", c: Config{Provider: "custom", Model: "m", BaseURL: "http://8.8.8.8/v1"}, wantErr: "base_url"},
		{name: "scheme case does not hide plain http", c: Config{Provider: "custom", Model: "m", BaseURL: "HTTP://llm.example.com/v1"}, wantErr: "base_url"},
		{name: "custom needs a base_url", c: Config{Provider: "custom", Model: "m"}, wantErr: "base_url"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := tc.c.Build()
			switch tc.wantErr {
			case "off":
				if p != nil || err != nil {
					t.Fatalf("got %v, %v, want nil, nil", p, err)
				}
			case "":
				if err != nil || p == nil || p.LeavesNetwork != tc.leaves || p.Name != tc.c.Provider || p.APIKey != tc.c.APIKey {
					t.Fatalf("got %+v, %v", p, err)
				}
			default:
				if err == nil || p != nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, %v, want an error naming %q", p, err, tc.wantErr)
				}
				for _, secret := range []string{testKey, testSecret} {
					if strings.Contains(err.Error(), secret) {
						t.Errorf("error %q leaks a secret", err)
					}
				}
			}
		})
	}
}
