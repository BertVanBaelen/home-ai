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
		if err != nil || c.Provider != "" || len(c.Clients) != 0 {
			t.Fatalf("got %v, %v", c, err)
		}
	})
	t.Run("empty file and no provider are off", func(t *testing.T) {
		for _, body := range []string{"", " \n", "{}", `{"provider":"","api_key":null,"clients":[]}`, `{"clients":null}`} {
			c, err := LoadConfig(writeOptions(t, body))
			if err != nil || c.Provider != "" || len(c.Clients) != 0 {
				t.Errorf("%q: got %v, %v", body, c, err)
			}
		}
	})
	t.Run("all keys, trimmed, other keys ignored", func(t *testing.T) {
		c, err := LoadConfig(writeOptions(t, `{"provider":"custom","api_key":" `+testKey+`\n","model":"qwen","base_url":"http://ollama:11434/v1",`+
			`"added_by_home_assistant":true}`))
		if err != nil || c.Provider != "custom" || c.APIKey != testKey || c.Model != "qwen" || c.BaseURL != "http://ollama:11434/v1" || len(c.Clients) != 0 {
			t.Fatalf("got %+v, %v", c, err)
		}
	})
	t.Run("two clients keep their order and get the default limit", func(t *testing.T) {
		c, err := LoadConfig(writeOptions(t, `{"provider":"gemini","api_key":"`+testKey+`","model":"m","clients":[`+
			`{"name":" bravo ","secret":" `+bravoSecret+`\n","profile":"saldo-categorise","show_requests":true,"context":"Bravo-context-text"},`+
			`{"name":"alpha","secret":"`+alphaSecret+`","profile":"saldo-categorise","daily_limit":50,"unknown_key":1}]}`))
		want := []Client{
			{Name: "bravo", Secret: bravoSecret, Profile: "saldo-categorise", DailyLimit: 300, ShowRequests: true, Context: "Bravo-context-text"},
			{Name: "alpha", Secret: alphaSecret, Profile: "saldo-categorise", DailyLimit: 50},
		}
		if err != nil || len(c.Clients) != 2 || c.Clients[0] != want[0] || c.Clients[1] != want[1] {
			t.Fatalf("got %#v, %v", c.Clients, err)
		}
	})
	t.Run("the old single-client options load with no clients", func(t *testing.T) {
		c, err := LoadConfig(writeOptions(t, `{"provider":"gemini","api_key":"`+testKey+`","model":"m","shared_secret":"`+testSecret+`","daily_limit":50,"show_requests":true}`))
		if err != nil || c.Provider != "gemini" || len(c.Clients) != 0 {
			t.Fatalf("got %+v, %v", c, err)
		}
	})
	t.Run("a wrong client is refused by its option path, without its value", func(t *testing.T) {
		for body, field := range map[string]string{
			`{"clients":[{"name":"alpha","secret":"` + alphaSecret + `","profile":"saldo-categorise"},{"name":"ALPHA","secret":"` + bravoSecret + `","profile":"saldo-categorise"}]}`:  "clients[1].name",
			`{"clients":[{"name":"alpha","secret":"` + alphaSecret + `","profile":"saldo-categorise"},{"name":"bravo","secret":" ` + alphaSecret + `","profile":"saldo-categorise"}]}`: "clients[1].secret",
			`{"clients":[{"name":"alpha","secret":"` + alphaSecret + `","profile":"saldo-categorise","daily_limit":-1}]}`:                                                              "clients[0].daily_limit",
			`{"clients":[{"name":"alpha","secret":"short-secret","profile":"saldo-categorise"}]}`:                                                                                      "clients[0].secret",
		} {
			_, err := LoadConfig(writeOptions(t, body))
			if err == nil || !strings.Contains(err.Error(), field) || strings.Contains(err.Error(), alphaSecret) || strings.Contains(err.Error(), "short-secret") {
				t.Errorf("%s: err = %v, want one naming %s", body, err, field)
			}
		}
	})
	t.Run("a secret padded with white space does not count its padding", func(t *testing.T) {
		// 15 characters between the spaces and the newline: 19 bytes raw, 15 once trimmed.
		_, err := LoadConfig(writeOptions(t, `{"clients":[{"name":"alpha","secret":"  fifteen-chars-x \n","profile":"saldo-categorise"}]}`))
		if err == nil || !strings.Contains(err.Error(), "clients[0].secret") || strings.Contains(err.Error(), "fifteen-chars-x") {
			t.Errorf("err = %v, want one naming clients[0].secret and not holding the value", err)
		}
	})
	t.Run("a broken file is an error without its text", func(t *testing.T) {
		for _, body := range []string{
			`{"api_key":"` + testKey + `","model":5}`,
			`{"api_key":"` + testKey + `",`,
			`[1]`,
			`{"clients":[{"name":"alpha","secret":"` + alphaSecret + `","daily_limit":"many"}]}`,
			`{"clients":[{"name":"alpha","secret":"` + alphaSecret + `","show_requests":"Bakkerij Jan"}]}`,
			`{"clients":"` + alphaSecret + `"}`,
		} {
			_, err := LoadConfig(writeOptions(t, body))
			if err == nil || strings.Contains(err.Error(), testKey) || strings.Contains(err.Error(), alphaSecret) || strings.Contains(err.Error(), "Bakkerij") {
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
	c := Config{Provider: "custom", APIKey: testKey, Model: "qwen", BaseURL: "http://user:hunter2@ollama/v1", Clients: twoClients(300, 50)}
	for _, got := range []string{c.String(), fmt.Sprint(c), fmt.Sprintf("%v %+v %s %#v", c, c, c, c), fmt.Sprint(&c)} {
		for _, secret := range []string{testKey, alphaSecret, bravoSecret, "Bravo-context-text", "hunter2"} {
			if strings.Contains(got, secret) {
				t.Errorf("%q leaks %q", got, secret)
			}
		}
	}
	if s := c.String(); !strings.Contains(s, "custom") || !strings.Contains(s, "qwen") || !strings.Contains(s, "name=bravo") || !strings.Contains(s, "daily_limit=50") {
		t.Errorf("String() = %q, want provider, model and the clients", s)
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
				for _, secret := range []string{testKey, alphaSecret} {
					if strings.Contains(err.Error(), secret) {
						t.Errorf("error %q leaks a secret", err)
					}
				}
			}
		})
	}
}
