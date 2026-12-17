package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// contractCase is one golden file of contract/v1 (format: contract/v1/README.md).
// Provider and State are gateway-side only: they script the stub provider and
// the limiter for a replay.
type contractCase struct {
	Name       string            `json:"name"`
	Summary    string            `json:"summary"`
	Method     string            `json:"method"`
	Path       string            `json:"path"`
	Auth       string            `json:"auth"` // "client", "none" or "wrong"
	Request    json.RawMessage   `json:"request"`
	RawRequest string            `json:"rawRequest"`
	Provider   *contractProvider `json:"provider"`
	State      *contractState    `json:"state"`
	Status     int               `json:"status"`
	Response   json.RawMessage   `json:"response"`

	file string // base name of the file the case was read from
}

type contractProvider struct {
	Answer string `json:"answer"` // what the stub says: "none", an id or any text
	Fail   bool   `json:"fail"`
}

type contractState struct {
	Off       bool `json:"off"`       // no provider chosen
	LimitUsed int  `json:"limitUsed"` // calls the client has already used today
}

// loadCases reads every contract/v1/*.json, sorted by case name. A file that is
// not exactly one case object with known keys fails the test.
func loadCases(t testing.TB) []contractCase {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "contract", "v1", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []contractCase
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		c := contractCase{file: filepath.Base(f)}
		if err := dec.Decode(&c); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if dec.Decode(&struct{}{}) != io.EOF {
			t.Fatalf("%s: more than one JSON value", f)
		}
		cases = append(cases, c)
	}
	slices.SortFunc(cases, func(a, b contractCase) int { return strings.Compare(a.Name, b.Name) })
	return cases
}

var requiredCases = []string{
	"status_ready", "status_off",
	"choose_answered", "choose_none", "choose_answer_not_offered", "choose_hostile_text", "choose_text_clipped",
	"err_bad_request_unknown_field", "err_bad_request_missing_field", "err_bad_request_option_id_none",
	"err_bad_request_duplicate_option_id", "err_bad_request_no_options", "err_bad_request_second_object",
	"err_unauthorized_wrong_secret", "err_unauthorized_no_header",
	"err_daily_limit", "err_provider", "err_off",
}

// errorStatus is the status of each error code of contract v1 (wrong_kind is reserved).
var errorStatus = map[string]int{
	"bad_request": 400, "unauthorized": 401, "daily_limit": 429, "provider": 502, "off": 503, "internal": 500,
}

// errCases ties an err_ case name (or its prefix) to the status and the error code it shows.
var errCases = map[string]struct {
	status int
	code   string
}{
	"err_daily_limit":   {429, "daily_limit"},
	"err_off":           {503, "off"},
	"err_provider":      {502, "provider"},
	"err_unauthorized_": {401, "unauthorized"},
	"err_bad_request_":  {400, "bad_request"},
}

var statusKeys = []string{"client", "contract", "enabled", "kind", "leavesNetwork", "limit", "model", "profile", "provider", "ready"}

// keysOf returns the sorted keys of a JSON object, or nil when raw is not one.
func keysOf(raw json.RawMessage) []string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func TestContractCasesAreWellFormed(t *testing.T) {
	cases := loadCases(t)
	have := map[string]bool{}
	for _, c := range cases {
		have[c.Name] = true
	}
	for _, name := range requiredCases {
		if !have[name] {
			t.Errorf("missing case %q", name)
		}
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) { checkCase(t, c) })
	}
}

func checkCase(t *testing.T, c contractCase) {
	if c.file != c.Name+".json" {
		t.Errorf("name %q does not match file %q", c.Name, c.file)
	}
	if c.Summary == "" {
		t.Error("no summary")
	}
	if want := map[string]string{"/v1/status": "GET", "/v1/choose": "POST"}[c.Path]; want == "" || c.Method != want {
		t.Errorf("%s %s is not a route of v1", c.Method, c.Path)
	}
	wantAuth := map[string]string{"err_unauthorized_wrong_secret": "wrong", "err_unauthorized_no_header": "none"}[c.Name]
	if wantAuth == "" {
		wantAuth = "client"
	}
	if c.Auth != wantAuth {
		t.Errorf("auth = %q, want %q", c.Auth, wantAuth)
	}
	if !slices.Contains([]int{200, 400, 401, 429, 500, 502, 503}, c.Status) {
		t.Errorf("status %d is not one of v1", c.Status)
	}

	// The request: a GET has none, a POST has exactly one of request and rawRequest.
	hasRequest := len(c.Request) > 0 && string(c.Request) != "null"
	if c.Method == "GET" && (hasRequest || c.RawRequest != "") || c.Method == "POST" && hasRequest == (c.RawRequest != "") {
		t.Errorf("request shape: GET takes no body, POST takes request or rawRequest (request %v, rawRequest %v)", hasRequest, c.RawRequest != "")
	}

	// The response: an error is exactly {"error": code}, a success follows its route.
	if isErr := strings.HasPrefix(c.Name, "err_"); isErr != (c.Status != 200) {
		t.Errorf("name %q and status %d disagree about error or success", c.Name, c.Status)
	}
	if c.Status != 200 {
		var body map[string]string
		if err := json.Unmarshal(c.Response, &body); err != nil || len(body) != 1 {
			t.Fatalf("response %s is not exactly {\"error\": code}", c.Response)
		}
		if want, ok := errorStatus[body["error"]]; !ok || want != c.Status {
			t.Errorf("error %q does not go with status %d", body["error"], c.Status)
		}
		found := false
		for name, want := range errCases {
			if c.Name == name || (strings.HasSuffix(name, "_") && strings.HasPrefix(c.Name, name)) {
				found = true
				if c.Status != want.status || body["error"] != want.code {
					t.Errorf("%s answers %d %q, want %d %q", c.Name, c.Status, body["error"], want.status, want.code)
				}
			}
		}
		if !found {
			t.Errorf("%s is an err_ case that errCases does not know: add it", c.Name)
		}
	}
	if strings.HasPrefix(c.Name, "choose_") {
		var body map[string]json.RawMessage
		_ = json.Unmarshal(c.Response, &body)
		choice, ok := body["choice"]
		if len(body) != 1 || !ok || (string(choice) != "null" && !strings.HasPrefix(string(choice), `"`)) {
			t.Errorf("response %s is not exactly {\"choice\": string or null}", c.Response)
		}
		if c.Provider == nil || c.Provider.Answer == "" || c.Provider.Fail {
			t.Fatal("a choose case needs provider.answer to be replayable")
		}
		// The choice follows from the provider's answer: an offered answer comes back as it
		// is, "none" and an answer that was not offered come back as null.
		var req struct {
			Options []struct{ ID string } `json:"options"`
		}
		_ = json.Unmarshal(c.Request, &req)
		offered := false
		for _, o := range req.Options {
			offered = offered || o.ID == c.Provider.Answer
		}
		var got *string
		_ = json.Unmarshal(body["choice"], &got)
		wantNull := map[string]bool{"choose_none": true, "choose_hostile_text": true, "choose_answer_not_offered": true}[c.Name]
		switch {
		case wantNull != (got == nil):
			t.Errorf("choice %s: %s must be null only for none, hostile text and an answer not offered", body["choice"], c.Name)
		case got != nil && (*got != c.Provider.Answer || !offered):
			t.Errorf("choice %q must be the offered answer %q of the provider", *got, c.Provider.Answer)
		}
		if c.Name == "choose_answer_not_offered" && offered {
			t.Errorf("provider.answer %q is among the offered ids", c.Provider.Answer)
		}
	}
	if strings.HasPrefix(c.Name, "status_") {
		if !slices.Equal(keysOf(c.Response), statusKeys) {
			t.Errorf("status keys = %v, want %v", keysOf(c.Response), statusKeys)
		}
		var st struct {
			Contract      int    `json:"contract"`
			Enabled       bool   `json:"enabled"`
			Ready         bool   `json:"ready"`
			Provider      string `json:"provider"`
			Model         string `json:"model"`
			LeavesNetwork bool   `json:"leavesNetwork"`
			Client        string `json:"client"`
			Profile       string `json:"profile"`
			Kind          string `json:"kind"`
			Limit         struct {
				PerDay    int `json:"perDay"`
				UsedToday int `json:"usedToday"`
			} `json:"limit"`
		}
		_ = json.Unmarshal(c.Response, &st)
		lim := st.Limit
		var raw map[string]json.RawMessage
		_ = json.Unmarshal(c.Response, &raw)
		if !slices.Equal(keysOf(raw["limit"]), []string{"perDay", "usedToday"}) {
			t.Errorf("limit %s is not {perDay, usedToday}", raw["limit"])
		}
		if st.Contract != 1 || st.Client != "saldo" || st.Profile != "saldo-categorise" || st.Kind != "choose" || lim.PerDay != 300 {
			t.Errorf("status identity wrong: %+v", st)
		}
		switch c.Name {
		case "status_ready":
			if !st.Enabled || !st.Ready || c.State == nil || c.State.LimitUsed != 12 || lim.UsedToday != 12 {
				t.Error("status_ready: enabled and ready, with state.limitUsed 12 equal to usedToday 12")
			}
			if st.Provider != "custom" || st.Model != "test-model" || st.LeavesNetwork {
				t.Errorf("status_ready: provider %q model %q leavesNetwork %v, want custom, test-model, false", st.Provider, st.Model, st.LeavesNetwork)
			}
		case "status_off":
			if st.Enabled || st.Ready || c.State == nil || !c.State.Off || lim.UsedToday != 0 {
				t.Error("status_off: not enabled, not ready, state.off, usedToday 0")
			}
			if st.Provider != "" || st.Model != "" || st.LeavesNetwork {
				t.Errorf("status_off: provider %q model %q leavesNetwork %v, want empty, empty, false", st.Provider, st.Model, st.LeavesNetwork)
			}
		}
	}

	// What each case needs from the gateway to be replayed.
	switch c.Name {
	case "err_off":
		if c.State == nil || !c.State.Off {
			t.Error("err_off needs state.off")
		}
	case "err_daily_limit":
		if c.State == nil || c.State.LimitUsed != 300 {
			t.Error("err_daily_limit needs state.limitUsed equal to the cap, 300")
		}
	case "err_provider":
		if c.Provider == nil || !c.Provider.Fail {
			t.Error("err_provider needs provider.fail")
		}
	case "choose_answered":
		var req struct {
			Options []struct{ ID string } `json:"options"`
		}
		if err := json.Unmarshal(c.Request, &req); err != nil || len(req.Options) < 2 || c.Provider == nil || req.Options[1].ID != c.Provider.Answer {
			t.Error("choose_answered: the answer must be the id of the second option")
		}
	case "choose_text_clipped":
		var req struct {
			Fields struct{ Counterparty string } `json:"fields"`
		}
		if err := json.Unmarshal(c.Request, &req); err != nil || utf8.RuneCountInString(req.Fields.Counterparty) != 300 {
			t.Error("choose_text_clipped: the counterparty must be 300 characters")
		}
	case "err_bad_request_second_object":
		dec := json.NewDecoder(strings.NewReader(c.RawRequest))
		var first, second map[string]any
		if dec.Decode(&first) != nil || dec.Decode(&second) != nil || dec.Decode(&struct{}{}) != io.EOF {
			t.Error("rawRequest must be exactly two JSON objects")
		}
	}
}

// TestContractGolden replays every golden case against a real handler: a client
// "saldo" (profile saldo-categorise, cap 300) and a stub provider scripted by the
// case. The status and the JSON body must equal the case's exactly.
func TestContractGolden(t *testing.T) {
	const (
		name   = "saldo"
		secret = "golden-secret-0123456789"
		perDay = 300
	)
	cases := loadCases(t)
	if len(cases) == 0 { // an empty glob (a moved folder) must not pass as "all cases replayed"
		t.Fatal("no golden files")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			var p *Provider
			if c.State == nil || !c.State.Off {
				stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch {
					case c.Provider == nil:
						t.Error("the provider was called by a case that scripts none")
						http.Error(w, "unscripted", http.StatusInternalServerError)
					case c.Provider.Fail:
						http.Error(w, "boom", http.StatusInternalServerError)
					default:
						answer, _ := json.Marshal(map[string]string{"choice": c.Provider.Answer})
						io.WriteString(w, completion(string(answer)))
					}
				}))
				defer stub.Close()
				pr, err := Preset("custom", testKey, "test-model", stub.URL)
				if err != nil {
					t.Fatal(err)
				}
				p = &pr
			}

			now := func() time.Time { return time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC) }
			// state.limitUsed is the count the limiter's file holds for today: the same state
			// as that many Takes, without 300 file renames (Windows refuses some of those).
			limitPath := filepath.Join(t.TempDir(), "limit.json")
			if c.State != nil && c.State.LimitUsed > 0 {
				raw, err := json.Marshal(limitState{Date: now().Format("2006-01-02"), Counts: map[string]int{name: c.State.LimitUsed}})
				if err != nil {
					t.Fatalf("seeding state.limitUsed: %v", err)
				}
				if err := os.WriteFile(limitPath, raw, 0o600); err != nil {
					t.Fatalf("seeding state.limitUsed: %v", err)
				}
			}
			limiter := NewLimiter(limitPath, now)
			clients := []Client{{Name: name, Secret: secret, Profile: "saldo-categorise", DailyLimit: perDay}}
			h := NewHandler(clients, p, limiter, slog.New(slog.NewTextHandler(io.Discard, nil)), NewLogs(LogSize, []LogSpec{{Name: name}}))

			body := c.RawRequest
			if body == "" && len(c.Request) > 0 && string(c.Request) != "null" {
				body = string(c.Request)
			}
			req := httptest.NewRequest(c.Method, c.Path, strings.NewReader(body))
			switch c.Auth {
			case "client":
				req.Header.Set("Authorization", "Bearer "+secret)
			case "wrong":
				req.Header.Set("Authorization", "Bearer wrong-"+secret)
			case "none":
			default:
				t.Fatalf("auth %q", c.Auth)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != c.Status {
				t.Errorf("status = %d, want %d (body %s)", rec.Code, c.Status, rec.Body)
			}
			var got, want any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("response %q is not JSON: %v", rec.Body, err)
			}
			if err := json.Unmarshal(c.Response, &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("response = %s, want %s", rec.Body.Bytes(), c.Response)
			}
		})
	}
}
