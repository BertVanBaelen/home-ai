package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestMCPAddress(t *testing.T) {
	for raw, want := range map[string]string{
		"http://a0b1-kaleido:8098/mcp": "http://a0b1-kaleido:8098/mcp",
		"http://192.168.1.5:8098/mcp":  "http://192.168.1.5:8098/mcp",
		"https://kaleido.local/mcp":    "https://kaleido.local/mcp",
		"":                             "",
	} {
		if got, err := mcpAddress(raw); err != nil || got != want {
			t.Errorf("%q: %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"http://example.com/mcp", "https://example.com/mcp", "http://8.8.8.8/mcp", "ftp://app/mcp",
		"http://u:p@app/mcp", "http://app/mcp?x=1", "app:8098/mcp", " "} {
		if _, err := mcpAddress(raw); !errors.Is(err, errMCPAddress) {
			t.Errorf("%q accepted: %v", raw, err)
		}
	}

	const address = "http://app:8098/mcp"
	cfg := Config{Provider: "custom", BaseURL: "http://model:1/v1", Model: "m",
		Clients: []Client{{Name: "legacy", Secret: testSecret, Profile: "saldo-categorise", DailyLimit: 3}}}
	s := projectStore(t, cfg)
	ui := s.UI(NewLimiter(filepath.Join(t.TempDir(), "limit"), time.Now), testAddress)
	body := func(id, url string) string {
		if id == "legacy" {
			return `{"id":"legacy","mcp_url":"` + url + `","v1":"sort","default":"sort","features":[{"id":"sort","kind":"choose","provider":"custom","model":"m"}]}`
		}
		return `{"id":"` + id + `","mcp_url":"` + url + `","daily_limit":5,"root":{"kind":"chat","provider":"custom","model":"m"}}`
	}
	if w := adminPost(ui, "create", s.token, body("app", "")); w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if raw, _ := os.ReadFile(s.path); strings.Contains(string(raw), "mcp_url") {
		t.Error("an unused address is in the file: an older version would refuse it")
	}
	for _, id := range []string{"app", "legacy"} {
		if w := adminPost(ui, "update", s.token, body(id, address)); w.Code != 200 {
			t.Fatalf("%s: %d %s", id, w.Code, w.Body)
		}
		if w := adminPost(ui, "update", s.token, body(id, "http://example.com/mcp")); w.Code != 400 || !strings.Contains(w.Body.String(), `"mcp_address"`) {
			t.Fatalf("%s took an address on the internet: %d %s", id, w.Code, w.Body)
		}
	}
	again, err := OpenProjects(s.path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	for _, id := range []string{"app", "legacy"} {
		if got := again.find(id).mcp; got != address {
			t.Errorf("%s has address %q after a restart", id, got)
		}
	}
}

const (
	appToken  = "made-up-token-of-a-question"
	daysTool  = `{"name":"days","description":"What was written.","inputSchema":{"type":"object","properties":{"from":{"type":"string"}}}}`
	daysList  = `{"resultType":"complete","tools":[` + daysTool + `],"ttlMs":0,"cacheScope":"private"}`
	daysReply = `{"resultType":"complete","content":[{"type":"text","text":"14 dec: slept badly"}],"isError":false}`
)

func rpcResult(result string) string { return `{"jsonrpc":"2.0","id":1,"result":` + result + `}` }

// testApp is an application's MCP server and the client Home AI uses for it.
func testApp(t *testing.T, h http.HandlerFunc) mcpClient {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return mcpClient{url: srv.URL + "/mcp", token: appToken, http: newClient()}
}

// daysApp has one tool and hands every tools/call to called.
func daysApp(t *testing.T, called func(args string) string) mcpClient {
	t.Helper()
	return testApp(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Params struct{ Arguments json.RawMessage }
		}
		json.NewDecoder(r.Body).Decode(&body)
		if r.Header.Get("Mcp-Method") == "tools/list" {
			io.WriteString(w, rpcResult(daysList))
			return
		}
		io.WriteString(w, called(string(body.Params.Arguments)))
	})
}

func TestMCPWire(t *testing.T) {
	var got []string
	m := testApp(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, string(body))
		method := r.Header.Get("Mcp-Method")
		for name, want := range map[string]string{
			"Authorization": "Bearer " + appToken, "Content-Type": "application/json", "Accept": "application/json, text/event-stream",
			"MCP-Protocol-Version": "2026-07-28", "Mcp-Name": map[string]string{"tools/call": "days"}[method], "Origin": "",
		} {
			if v := r.Header.Get(name); v != want {
				t.Errorf("%s: header %s is %q, want %q", method, name, v, want)
			}
		}
		if !r.Close {
			t.Errorf("%s: the connection stays open", method)
		}
		if r.Method != "POST" || r.URL.Path != "/mcp" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		io.WriteString(w, rpcResult(map[string]string{"tools/list": daysList, "tools/call": daysReply}[method]))
	})
	list, err := m.tools(t.Context())
	if err != nil || len(list) != 1 || list[0].Name != "days" || list[0].Description != "What was written." || !strings.Contains(string(list[0].InputSchema), `"from"`) {
		t.Fatalf("list: %+v, %v", list, err)
	}
	text, problem, err := m.call(t.Context(), "days", json.RawMessage(`{"from":"2026-12-14"}`))
	if err != nil || problem != "" || text != "14 dec: slept badly" {
		t.Fatalf("call: %q, %v", text, err)
	}
	const meta = `"_meta":{"io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/protocolVersion":"2026-07-28"}`
	for i, want := range []string{
		`{"id":1,"jsonrpc":"2.0","method":"tools/list","params":{` + meta + `}}`,
		`{"id":1,"jsonrpc":"2.0","method":"tools/call","params":{` + meta + `,"arguments":{"from":"2026-12-14"},"name":"days"}}`,
	} {
		if got[i] != want {
			t.Errorf("sent %s\nwant %s", got[i], want)
		}
	}
}

func TestMCPFailures(t *testing.T) {
	const private = "private-app-text"
	answer := func(code int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code); io.WriteString(w, body) }
	}
	tools := func(list string) http.HandlerFunc {
		return answer(200, rpcResult(`{"tools":[`+list+`]}`))
	}
	fails := func(t *testing.T, m mcpClient, err error) {
		t.Helper()
		if !errors.Is(err, errMCP) {
			t.Fatalf("got %v, want errMCP", err)
		}
		for _, secret := range []string{appToken, m.url, private} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("the error holds %q: %v", secret, err)
			}
		}
	}

	followed := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { followed = true }))
	defer target.Close()
	refused := `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"` + private + `"}}`
	for name, h := range map[string]http.HandlerFunc{
		"401":            answer(401, private),
		"401 with error": answer(401, refused),
		"500":            answer(500, refused),
		"redirect":       func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 307) },
		"no JSON":        answer(200, private),
		"stream":         answer(200, "event: message\ndata: "+rpcResult(daysList)+"\n\n"),
		"no result":      answer(200, `{"jsonrpc":"2.0","id":1}`),
		"wants input":    answer(200, rpcResult(`{"resultType":"input_required","tools":[`+daysTool+`]}`)),
	} {
		t.Run(name, func(t *testing.T) {
			m := testApp(t, h)
			_, err := m.tools(t.Context())
			fails(t, m, err)
			_, problem, err := m.call(t.Context(), "days", json.RawMessage(`{}`))
			fails(t, m, err)
			if problem != lookupFailed {
				t.Errorf("problem %q", problem)
			}
		})
	}
	if followed {
		t.Error("a redirect was followed")
	}
	t.Run("nobody there", func(t *testing.T) {
		m := testApp(t, nil)
		m.url = "http://127.0.0.1:1/mcp"
		_, err := m.tools(t.Context())
		fails(t, m, err)
	})

	many := func(n int) string {
		list := make([]string, n)
		for i := range list {
			list[i] = strings.Replace(daysTool, "days", "days"+string(rune('a'+i)), 1)
		}
		return strings.Join(list, ",")
	}
	for name, h := range map[string]http.HandlerFunc{
		"refused":       answer(400, refused),
		"no tools":      tools(""),
		"21 tools":      tools(many(21)),
		"double name":   tools(daysTool + "," + daysTool),
		"bad name":      tools(strings.Replace(daysTool, "days", "days.of", 1)),
		"long name":     tools(strings.Replace(daysTool, "days", strings.Repeat("d", 65), 1)),
		"schema string": tools(`{"name":"days","inputSchema":"x"}`),
		"schema null":   tools(`{"name":"days","inputSchema":null}`),
		"no schema":     tools(`{"name":"days"}`),
		"more pages":    answer(200, rpcResult(`{"tools":[`+daysTool+`],"nextCursor":"2"}`)),
		"too large":     tools(strings.Replace(daysTool, "What", strings.Repeat("x", maxMCPBytes), 1)),
	} {
		t.Run("list "+name, func(t *testing.T) {
			m := testApp(t, h)
			_, err := m.tools(t.Context())
			fails(t, m, err)
		})
	}
	if list, err := testApp(t, tools(many(20))).tools(t.Context()); err != nil || len(list) != 20 {
		t.Errorf("20 tools: %d, %v", len(list), err)
	}

	text := func(s string) string {
		return rpcResult(`{"content":[{"type":"text","text":"` + s + `"}],"isError":true}`)
	}
	for name, tc := range map[string]struct {
		h             http.HandlerFunc
		want, problem string
	}{
		"tool error":    {answer(200, text("Give a date.")), "Give a date.", lookupError},
		"refused, 200":  {answer(200, refused), toolRefused, lookupRefused},
		"refused, 400":  {answer(400, refused), toolRefused, lookupRefused},
		"no text":       {answer(200, rpcResult(`{"content":[{"type":"image","data":"x"}]}`)), toolEmpty, lookupEmpty},
		"text too long": {answer(200, text(strings.Repeat("x", maxToolText+1))), toolTooLarge, lookupTooLarge},
		"body too long": {answer(200, text(strings.Repeat("x", maxMCPBytes))), toolTooLarge, lookupTooLarge},
		"longest text":  {answer(200, text(strings.Repeat("x", maxToolText))), strings.Repeat("x", maxToolText), lookupError},
		"two texts":     {answer(200, rpcResult(`{"content":[{"type":"text","text":"a"},{"type":"text","text":"b"}]}`)), "a\nb", ""},
	} {
		t.Run("call "+name, func(t *testing.T) {
			if got, problem, err := testApp(t, tc.h).call(t.Context(), "days", json.RawMessage(`{}`)); err != nil || got != tc.want || problem != tc.problem {
				t.Errorf("got %.80q, problem %q, %v", got, problem, err)
			}
		})
	}
}

// asks is a chat completion in which the model wants tools: pairs of a name and
// the arguments. The extra field stands for what a provider adds, such as Gemini's signature.
func asks(calls ...string) string {
	var list []any
	for i := 0; i < len(calls); i += 2 {
		list = append(list, map[string]any{"id": fmt.Sprintf("call-%d", i/2), "type": "function",
			"function":      map[string]string{"name": calls[i], "arguments": calls[i+1]},
			"extra_content": map[string]any{"google": map[string]string{"thought_signature": "c2ln+/<&>="}}})
	}
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": nil, "tool_calls": list}}},
		"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 1},
	})
	return string(b)
}

// chatBody is what the model was sent.
type chatBody struct {
	Messages []map[string]any
	Tools    []struct {
		Type     string
		Function struct {
			Name, Description string
			Parameters        map[string]any
		}
	}
	ToolChoice string `json:"tool_choice"`
}

// script is a model that gives answers in order, the last one again and again.
func script(t *testing.T, answers ...string) (Provider, *[]chatBody) {
	t.Helper()
	var got []chatBody
	p := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw)+fmt.Sprint(r.Header), appToken) {
			t.Error("the model got the token")
		}
		var b chatBody
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Error(err)
		}
		got = append(got, b)
		io.WriteString(w, answers[min(len(got), len(answers))-1])
	})
	return p, &got
}

func free() error { return nil }

func TestToolLoop(t *testing.T) {
	first := asks("days", `{"from":"2026-12-14"}`)
	p, got := script(t, first, withUsage("You slept badly.", `{"prompt_tokens":20,"completion_tokens":5}`))
	var called []string
	m := daysApp(t, func(args string) string { called = append(called, args); return rpcResult(daysReply) })
	reply, used, err := p.chatWithTools(t.Context(), "Be brief.", "How did I sleep?", m, free)
	if err != nil || reply != "You slept badly." {
		t.Fatalf("%q, %v", reply, err)
	}
	if used.Calls != 2 || used.names() != "days" || deref(used.In) != "30" || deref(used.Out) != "6" {
		t.Errorf("used %d calls, tools %v, tokens %s/%s", used.Calls, used.Lookups, deref(used.In), deref(used.Out))
	}
	if strings.Join(called, "|") != `{"from":"2026-12-14"}` {
		t.Errorf("the application got %v", called)
	}
	b := *got
	if len(b[0].Tools) != 1 || b[0].Tools[0].Type != "function" || b[0].Tools[0].Function.Name != "days" ||
		b[0].Tools[0].Function.Description != "What was written." || b[0].Tools[0].Function.Parameters["type"] != "object" || b[0].ToolChoice != "" {
		t.Errorf("offered %+v", b[0])
	}
	var sent struct {
		Choices []struct{ Message map[string]any }
	}
	json.Unmarshal([]byte(first), &sent)
	if len(used.Lookups) != 1 || used.Lookups[0].Arguments != `{"from":"2026-12-14"}` || used.Lookups[0].Problem != "" || used.Lookups[0].Bytes != len("14 dec: slept badly") {
		t.Errorf("lookups %+v", used.Lookups)
	}
	want := []map[string]any{{"role": "system", "content": "Be brief."}, {"role": "user", "content": "How did I sleep?"}, sent.Choices[0].Message,
		{"role": "tool", "tool_call_id": "call-0", "content": "14 dec: slept badly"}}
	if fmt.Sprint(b[1].Messages) != fmt.Sprint(want) {
		t.Errorf("second request has %v\nwant %v", b[1].Messages, want)
	}
}

func TestToolLoopBounds(t *testing.T) {
	var ran int
	m := daysApp(t, func(string) string { ran++; return rpcResult(daysReply) })

	// An own server may not know tool_choice, as Ollama: there the last call offers no tools.
	more := asks("days", "{}")
	for name, choice := range map[string]string{"custom": "", "local": "", "gemini": "none", "openai": "none"} {
		ran = 0
		p, got := script(t, more, more, more, more, completion("Enough."))
		p.Name = name
		reply, used, err := p.chatWithTools(t.Context(), "", "x", m, free)
		if err != nil || reply != "Enough." || used.Calls != 5 || len(*got) != 5 || ran != 4 {
			t.Fatalf("%s: %q, %v after %d model calls and %d tools", name, reply, err, used.Calls, ran)
		}
		for i, b := range *got {
			if last := i == 4; last && (b.ToolChoice != choice || (len(b.Tools) == 0) != (choice == "")) || !last && (b.ToolChoice != "" || len(b.Tools) != 1) {
				t.Errorf("%s: model call %d has tool_choice %q and %d tools", name, i+1, b.ToolChoice, len(b.Tools))
			}
		}
	}

	ran = 0
	var eleven []string
	for range 11 {
		eleven = append(eleven, "days", "{}")
	}
	p, got := script(t, asks(eleven...), completion("Done."))
	reply, used, err := p.chatWithTools(t.Context(), "", "x", m, free)
	if err != nil || reply != "Done." || ran != 10 {
		t.Fatalf("%q, %v after %d tools", reply, err, ran)
	}
	second := (*got)[1]
	if len(second.Messages) != 13 || second.Messages[12]["content"] != toolSpent || second.Messages[11]["content"] == toolSpent || len(second.Tools) != 0 {
		t.Errorf("after 11 tools: %v", second)
	}

	for name, answer := range map[string]string{"empty": completion(" "), "too long": completion(strings.Repeat("x", 8193))} {
		p, _ = script(t, answer)
		if _, _, err = p.chatWithTools(t.Context(), "", "x", m, free); !errors.Is(err, errUnreadable) {
			t.Errorf("%s answer: %v", name, err)
		}
	}

	// The daily limit is asked before every model call, and its error comes back as it is.
	p, got = script(t, asks("days", "{}"))
	budget := 2
	take := func() error {
		if budget--; budget < 0 {
			return ErrDailyLimit
		}
		return nil
	}
	if _, used, err = p.chatWithTools(t.Context(), "", "x", m, take); !errors.Is(err, ErrDailyLimit) || used.Calls != 2 || len(*got) != 2 {
		t.Errorf("limit: %v after %d calls", err, used.Calls)
	}

	asked := false
	m = testApp(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) })
	if _, used, err = p.chatWithTools(t.Context(), "", "x", m, func() error { asked = true; return nil }); !errors.Is(err, errMCP) || asked || used.Calls != 0 {
		t.Errorf("without tools: %v, limit asked: %v", err, asked)
	}
}

func TestToolLoopModelMistakes(t *testing.T) {
	p, got := script(t, asks("made_up", "{}", "days", "[]", "days", "nope", "days", ""), completion("Done."))
	var called []string
	m := daysApp(t, func(args string) string { called = append(called, args); return rpcResult(daysReply) })
	_, used, err := p.chatWithTools(t.Context(), "", "x", m, free)
	if err != nil || strings.Join(called, "|") != "{}" || used.names() != "days" {
		t.Fatalf("%v, the application got %v, used %v", err, called, used.Lookups)
	}
	for i, want := range []string{toolUnknown, toolNoObject, toolNoObject, "14 dec: slept badly"} {
		if c := (*got)[1].Messages[2+i]["content"]; c != want {
			t.Errorf("call %d gave the model %q, want %q", i, c, want)
		}
	}
}

// A call that got no result is listed too, without a size: the texts the model gets instead are our own.
func TestToolLoopListsFailedCalls(t *testing.T) {
	p, _ := script(t, asks("days", "{}", "days", `{"from":"gone"}`))
	m := testApp(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch {
		case r.Header.Get("Mcp-Method") == "tools/list":
			io.WriteString(w, rpcResult(daysList))
		case strings.Contains(string(raw), "gone"):
			w.WriteHeader(503)
		default:
			w.WriteHeader(400)
			io.WriteString(w, `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"no"}}`)
		}
	})
	_, used, err := p.chatWithTools(t.Context(), "", "x", m, free)
	for i := range used.Lookups {
		used.Lookups[i].Millis = 0
	}
	want := []Lookup{{Tool: "days", Arguments: "{}", Problem: lookupRefused}, {Tool: "days", Arguments: `{"from":"gone"}`, Problem: lookupFailed}}
	if !errors.Is(err, errMCP) || !slices.Equal(used.Lookups, want) {
		t.Errorf("%v, lookups %+v", err, used.Lookups)
	}
}

// Some servers send the arguments as an object instead of a string that holds one.
func TestToolLoopObjectArguments(t *testing.T) {
	p, _ := script(t, strings.Replace(asks("days", "OBJECT"), `"OBJECT"`, `{"from":"2026-12-14"}`, 1), completion("Done."))
	var called string
	m := daysApp(t, func(args string) string { called = args; return rpcResult(daysReply) })
	if reply, _, err := p.chatWithTools(t.Context(), "", "x", m, free); err != nil || reply != "Done." || called != `{"from":"2026-12-14"}` {
		t.Errorf("%q, %v, the application got %s", reply, err, called)
	}
}

// answerAfter is an in-memory server: synctest's clock does not work with a real network.
func answerAfter(d time.Duration, body func(r *http.Request) string) *http.Client {
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		select {
		case <-time.After(d):
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		w := httptest.NewRecorder()
		io.WriteString(w, body(r))
		return w.Result(), nil
	})}
}

func TestToolLoopTime(t *testing.T) {
	list := func(r *http.Request) string {
		if r.Header.Get("Mcp-Method") == "tools/list" {
			return rpcResult(daysList)
		}
		return rpcResult(daysReply)
	}
	calls := []string{"days", "{}"}
	run := func(ctx context.Context, model, app time.Duration, offered *[]int) (string, toolUse, time.Duration, error) {
		p := Provider{Name: "custom", BaseURL: "http://model/v1", Model: "m", Client: answerAfter(model, func(r *http.Request) string {
			var b chatBody
			json.NewDecoder(r.Body).Decode(&b)
			*offered = append(*offered, len(b.Tools))
			if len(b.Tools) == 0 {
				return completion("Done.")
			}
			return asks(calls...)
		})}
		start := time.Now()
		reply, used, err := p.chatWithTools(ctx, "", "x", mcpClient{url: "http://app/mcp", token: appToken, http: answerAfter(app, list)}, free)
		return reply, used, time.Since(start), err
	}
	synctest.Test(t, func(t *testing.T) {
		var offered []int
		if _, _, took, err := run(t.Context(), time.Second, time.Hour, &offered); !errors.Is(err, errMCP) || errors.Is(err, errTimeout) || took != 10*time.Second || len(offered) != 0 {
			t.Errorf("an application that hangs: %v after %v", err, took)
		}
		// 4 s for the list, then 9 s for the model and 4 s for the tool: 13, 26 and 39 s after it.
		if reply, _, _, err := run(t.Context(), 9*time.Second, 4*time.Second, &offered); err != nil || reply != "Done." || fmt.Sprint(offered) != "[1 1 0]" {
			t.Errorf("a slow question: %q, %v, tools offered %v", reply, err, offered)
		}
		if _, _, took, err := run(t.Context(), 45*time.Second, 9*time.Second, &offered); !errors.Is(err, errTimeout) || took != 50*time.Second {
			t.Errorf("a slow model: %v after %v", err, took)
		}
		// 9 s for the list, 1 s for the model, then three tools of 9 s; at 37 s the other two are skipped.
		calls = []string{"days", "{}", "days", "{}", "days", "{}", "days", "{}", "days", "{}"}
		if reply, used, took, err := run(t.Context(), time.Second, 9*time.Second, &offered); err != nil || reply != "Done." || len(used.Lookups) != 3 || took != 38*time.Second {
			t.Errorf("slow tools in one answer: %q, %v after %v and %d tools", reply, err, took, len(used.Lookups))
		}
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		stopped, stop := context.WithCancel(ctx)
		time.AfterFunc(5*time.Second, stop)
		if _, used, took, err := run(stopped, 2*time.Second, 2*time.Second, &offered); err == nil || took != 5*time.Second || used.Calls != 1 {
			t.Errorf("stopped: %v after %v and %d model calls", err, took, used.Calls)
		}
	})
}

func TestChatWithAppData(t *testing.T) {
	var appCalls int
	appUp := true
	m := testApp(t, func(w http.ResponseWriter, r *http.Request) {
		appCalls++
		if r.Header.Get("Authorization") != "Bearer "+appToken {
			t.Error("the application got another token")
		}
		if !appUp {
			w.WriteHeader(503)
		} else if r.Header.Get("Mcp-Method") == "tools/list" {
			io.WriteString(w, rpcResult(daysList))
		} else {
			io.WriteString(w, rpcResult(`{"content":[{"type":"text","text":"private-result"}]}`))
		}
	})
	answers := []string{asks("days", `{"from":"private-args"}`, "private-invention", "{}"), completion("private-reply")}
	var bodies []string
	stub := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		io.WriteString(w, answers[(len(bodies)-1)%len(answers)])
	})
	s := projectStore(t, Config{Provider: "custom", BaseURL: stub.BaseURL, Model: "m"})
	project := func(id, url string, limit int) string {
		secret, err := s.create(Project{ID: id, DailyLimit: limit, ShowRequests: true, MCPURL: url,
			Root: &Feature{Kind: KindChat, Allowed: true, Provider: "custom", Model: "m"}})
		if err != nil {
			t.Fatal(err)
		}
		return secret
	}
	secret, plain := project("app", m.url, 5), project("plain", "", 5)
	var log bytes.Buffer
	l := NewLimiter(filepath.Join(t.TempDir(), "limit"), time.Now)
	g := rig{h: s.Handler(l, slog.New(slog.NewTextHandler(&log, nil)))}
	const question = `{"instructions":"private-instructions","message":"private-question","mcp_token":"` + appToken + `"}`

	for name, tc := range map[string]struct {
		secret, body string
		code         int
	}{
		"null":       {secret, `{"message":"x","mcp_token":null}`, 400},
		"empty":      {secret, `{"message":"x","mcp_token":""}`, 400},
		"19":         {secret, `{"message":"x","mcp_token":"` + strings.Repeat("a", 19) + `"}`, 400},
		"201":        {secret, `{"message":"x","mcp_token":"` + strings.Repeat("a", 201) + `"}`, 400},
		"space":      {secret, `{"message":"x","mcp_token":"` + strings.Repeat("a", 20) + ` b"}`, 400},
		"line break": {secret, `{"message":"x","mcp_token":"` + strings.Repeat("a", 20) + `\n"}`, 400},
		"twice":      {secret, `{"message":"x","mcp_token":"` + appToken + `","mcp_token":"` + appToken + `"}`, 400},
		"no address": {plain, question, 403},
	} {
		if code, _ := g.do("POST", "/v2/chat", tc.secret, tc.body); code != tc.code {
			t.Errorf("%s: %d, want %d", name, code, tc.code)
		}
	}
	if appCalls != 0 || len(bodies) != 0 {
		t.Fatal("a refused question went on")
	}

	if code, body := g.do("POST", "/v2/chat", secret, question); code != 200 || body != `{"reply":"private-reply"}` {
		t.Fatalf("%d %s", code, body)
	}
	if used, _ := l.Today("app", 5); used != 2 {
		t.Errorf("%d calls counted, want 2", used)
	}
	snapshot := func() Snapshot { return s.find("app").log.Snapshot(0, 0) }
	if e := snapshot().Entries[0]; e.Outcome != outAnswered || e.ModelCalls != 2 || e.Question != "private-question" || e.Instructions != "private-instructions" || e.Reply != "private-reply" ||
		len(e.Lookups) != 1 || e.Lookups[0].Tool != "days" || e.Lookups[0].Arguments != `{"from":"private-args"}` || e.Lookups[0].Bytes != len("private-result") {
		t.Errorf("entry %+v", e)
	}
	if !strings.Contains(bodies[0], `{"content":"private-instructions","role":"system"},{"content":"private-question","role":"user"}`) {
		t.Errorf("the model got %s", bodies[0])
	}

	// Without a token it is the chat it always was.
	answers, appCalls, bodies = []string{completion("plain")}, 0, nil
	if code, body := g.do("POST", "/v2/chat", secret, `{"message":"x"}`); code != 200 || body != `{"reply":"plain"}` || appCalls != 0 || strings.Contains(bodies[0], "tool") {
		t.Errorf("chat without a token: %d %s, sent %s", code, body, bodies)
	}
	if e := snapshot().Entries[0]; e.ModelCalls != 0 || e.Lookups != nil || e.Instructions != "" || strings.Contains(bodies[0], "system") {
		t.Errorf("entry without a token %+v", e)
	}

	appUp = false
	before := snapshot().Stats
	if code, body := g.do("POST", "/v2/chat", secret, question); code != 502 || body != `{"error":"mcp"}` {
		t.Errorf("application down: %d %s", code, body)
	}
	if used, _ := l.Today("app", 5); used != 3 {
		t.Errorf("a question without a model call was counted: %d", used)
	}
	if s := snapshot(); s.Entries[0].Outcome != outMCP || s.Stats.Calls != before.Calls || s.Stats.Counts[outMCP] != 1 {
		t.Errorf("application down: %+v", s.Stats)
	}

	// Two of five are left: the third model call of this question is refused.
	appUp, answers = true, []string{asks("days", "{}")}
	if code, body := g.do("POST", "/v2/chat", secret, question); code != 429 || body != `{"error":"daily_limit"}` {
		t.Errorf("limit halfway: %d %s", code, body)
	}
	if e := snapshot().Entries[0]; e.Outcome != outDailyLimit || e.ModelCalls != 2 {
		t.Errorf("limit halfway: %+v", e)
	}

	out := log.String()
	for _, want := range []string{"model_calls=2 tools=days", `error="application MCP server failed: status 503"`} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %s:\n%s", want, out)
		}
	}
	page, _ := json.Marshal(snapshot())
	file, _ := os.ReadFile(s.path)
	for name, text := range map[string]string{"log": out, "request page": string(page), "settings": string(file)} {
		// Not even with the texts shown: the token, a result, and a tool that the model made up.
		for _, private := range []string{appToken, "private-result", "private-invention"} {
			if strings.Contains(text, private) {
				t.Errorf("the %s holds %s", name, private)
			}
		}
	}
	if strings.Contains(string(file), "private-") {
		t.Error("the settings hold text of a call")
	}
	if strings.Contains(out, "private-") || strings.Contains(out, m.url) {
		t.Errorf("the log holds text of a call:\n%s", out)
	}
}

// An application's own instructions reach the model as such, apart from the question.
func TestChatInstructions(t *testing.T) {
	var bodies []string
	stub := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		io.WriteString(w, completion("Hi."))
	})
	s := projectStore(t, Config{Provider: "custom", BaseURL: stub.BaseURL, Model: "m"})
	secret, err := s.create(Project{ID: "app", DailyLimit: 5, Root: &Feature{Kind: KindChat, Allowed: true, Provider: "custom", Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	g := rig{h: s.Handler(NewLimiter(filepath.Join(t.TempDir(), "limit"), time.Now), slog.Default())}
	for body, want := range map[string]int{
		`{"instructions":" ","message":"x"}`:                                 400,
		`{"instructions":7,"message":"x"}`:                                   400,
		`{"instructions":"x"}`:                                               400,
		`{"instructions":"` + strings.Repeat("a", 4097) + `","message":"x"}`: 400,
		`{"instructions":"` + strings.Repeat("a", 4096) + `","message":"x"}`: 200,
	} {
		if code, _ := g.do("POST", "/v2/chat", secret, body); code != want {
			t.Errorf("%.40s: %d, want %d", body, code, want)
		}
	}
	if len(bodies) != 1 || !strings.Contains(bodies[0], `aaa","role":"system"},{"content":"x","role":"user"}`) {
		t.Errorf("the model got %d requests: %.300s", len(bodies), bodies)
	}
}

// Someone who stops a question costs nothing more. The log says so, since the calls until then count.
func TestChatWithAppDataStopped(t *testing.T) {
	m := daysApp(t, func(string) string { return rpcResult(daysReply) })
	asked, gone := make(chan struct{}), make(chan struct{})
	stub := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(asked)
		<-gone
	})
	s := projectStore(t, Config{Provider: "custom", BaseURL: stub.BaseURL, Model: "m"})
	secret, err := s.create(Project{ID: "app", DailyLimit: 5, MCPURL: m.url, Root: &Feature{Kind: KindChat, Allowed: true, Provider: "custom", Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	l := NewLimiter(filepath.Join(t.TempDir(), "limit"), time.Now)
	ctx, stop := context.WithCancel(t.Context())
	r := httptest.NewRequestWithContext(ctx, "POST", "/v2/chat", strings.NewReader(`{"message":"x","mcp_token":"`+appToken+`"}`))
	r.Header.Set("Authorization", "Bearer "+secret)
	go func() { <-asked; stop() }()
	var log bytes.Buffer
	w := httptest.NewRecorder()
	s.Handler(l, slog.New(slog.NewTextHandler(&log, nil))).ServeHTTP(w, r)
	close(gone)
	if w.Code != 499 || !strings.Contains(log.String(), "level=INFO msg=request path=/v2/chat status=499 client=app model_calls=1") {
		t.Errorf("status %d, log %s", w.Code, log.String())
	}
	used, _ := l.Today("app", 5)
	if entries := s.find("app").log.Snapshot(0, 0).Entries; used != 1 || len(entries) != 0 {
		t.Errorf("%d calls counted, entries %+v", used, entries)
	}
}
