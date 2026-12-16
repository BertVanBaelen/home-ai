package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
	}
	if strings.HasPrefix(c.Name, "choose_") {
		var body map[string]json.RawMessage
		_ = json.Unmarshal(c.Response, &body)
		choice, ok := body["choice"]
		if len(body) != 1 || !ok || (string(choice) != "null" && !strings.HasPrefix(string(choice), `"`)) {
			t.Errorf("response %s is not exactly {\"choice\": string or null}", c.Response)
		}
		if c.Provider == nil || c.Provider.Answer == "" || c.Provider.Fail {
			t.Error("a choose case needs provider.answer to be replayable")
		}
	}
	if strings.HasPrefix(c.Name, "status_") {
		if !slices.Equal(keysOf(c.Response), statusKeys) {
			t.Errorf("status keys = %v, want %v", keysOf(c.Response), statusKeys)
		}
		var st struct {
			Contract int    `json:"contract"`
			Enabled  bool   `json:"enabled"`
			Ready    bool   `json:"ready"`
			Client   string `json:"client"`
			Profile  string `json:"profile"`
			Kind     string `json:"kind"`
			Limit    struct {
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
		case "status_off":
			if st.Enabled || st.Ready || c.State == nil || !c.State.Off || lim.UsedToday != 0 {
				t.Error("status_off: not enabled, not ready, state.off, usedToday 0")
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
