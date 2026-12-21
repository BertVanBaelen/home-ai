package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	key    = "sk-test-key-0123"
	secret = "client-secret-abc"
)

// clients is the clients option with one client "saldo" holding secret.
func clients(extra string) string {
	return `"clients":[{"name":"saldo","secret":"` + secret + `","profile":"saldo-categorise"` + extra + `}]`
}

// start runs the add-on on two free ports (the API and the Ingress page) with the
// given options file content. stop ends it and returns the log and what run returned.
func start(t *testing.T, options string) (addr, ingressAddr, limitPath string, stop func() (string, error)) {
	t.Helper()
	dir := t.TempDir()
	optionsPath := filepath.Join(dir, "options.json")
	if options != "" {
		if err := os.WriteFile(optionsPath, []byte(options), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	limitPath = filepath.Join(dir, "limit.json")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ingressLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, ln, ingressLn, optionsPath, limitPath, slog.New(slog.NewTextHandler(logs, nil)))
	}()
	t.Cleanup(cancel)
	return ln.Addr().String(), ingressLn.Addr().String(), limitPath, func() (string, error) {
		cancel()
		select {
		case err := <-done:
			return logs.String(), err
		case <-time.After(5 * time.Second):
			t.Fatal("run did not stop")
			return "", nil
		}
	}
}

// A client without keep-alive: a pooled connection that was dialled but never
// used stays "new" for the server, and Shutdown waits 5 s for it.
var client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 10 * time.Second}

func call(t *testing.T, method, url, token, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b))
}

func TestRunServesThroughTheProvider(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"{\"choice\":\"7\"}"}}]}`)
	}))
	defer provider.Close()
	addr, _, limitPath, stop := start(t, `{"provider":"custom","model":"qwen","api_key":"`+key+`",`+clients(`,"daily_limit":1`)+`,`+
		`"base_url":"`+provider.URL+`/v1"}`)
	base := "http://" + addr

	if code, _ := call(t, "GET", base+"/healthz", "", ""); code != http.StatusOK {
		t.Errorf("healthz = %d", code)
	}
	if err := healthcheck(addr); err != nil {
		t.Errorf("healthcheck: %v", err)
	}
	choose := `{"fields":{"counterparty":"Bakkerij","communication":"","direction":"out"},"options":[{"id":"7","label":"Eten"}]}`
	if code, _ := call(t, "POST", base+"/v1/choose", "", choose); code != http.StatusUnauthorized {
		t.Errorf("choose without token = %d", code)
	}
	if code, body := call(t, "POST", base+"/v1/choose", secret, choose); code != http.StatusOK || body != `{"choice":"7"}` {
		t.Errorf("choose = %d %s", code, body)
	}
	// The cap of 1 is used up, and the count is on disk where the add-on keeps it.
	if code, _ := call(t, "POST", base+"/v1/choose", secret, choose); code != http.StatusTooManyRequests {
		t.Errorf("second choose = %d, want the daily limit", code)
	}
	if raw, err := os.ReadFile(limitPath); err != nil || !strings.Contains(string(raw), `"counts":{"saldo":1}`) {
		t.Errorf("limit file = %q, %v", raw, err)
	}

	logs, err := stop()
	if err != nil {
		t.Errorf("run = %v", err)
	}
	if !strings.Contains(logs, "qwen") || strings.Contains(logs, key) || strings.Contains(logs, secret) || strings.Contains(logs, "Bakkerij") {
		t.Errorf("log must name the model and hold no key, secret or call text:\n%s", logs)
	}
	if strings.Contains(logs, "no clients are configured") {
		t.Errorf("a warning about no clients while there is one:\n%s", logs)
	}
}

func TestRunWithoutProviderIsOff(t *testing.T) {
	addr, _, _, stop := start(t, "") // no options file at all
	if err := healthcheck(addr); err != nil {
		t.Errorf("healthcheck: %v", err)
	}
	if code, _ := call(t, "GET", "http://"+addr+"/v1/status", "", ""); code != http.StatusUnauthorized {
		t.Errorf("status without a secret = %d", code)
	}
	if _, err := stop(); err != nil {
		t.Errorf("run = %v", err)
	}
}

func TestRunRefusesBadOptions(t *testing.T) {
	_, _, _, stop := start(t, `{"provider":"gemini","model":"m",`+clients("")+`}`) // no api_key
	logs, err := stop()
	if err == nil || !strings.Contains(err.Error(), "api_key") || strings.Contains(err.Error()+logs, secret) {
		t.Errorf("run = %v, logs %q", err, logs)
	}

	t.Run("two clients with one secret", func(t *testing.T) {
		_, _, _, stop := start(t, `{"clients":[{"name":"a","secret":"`+secret+`","profile":"saldo-categorise"},{"name":"b","secret":"`+secret+`","profile":"saldo-categorise"}]}`)
		logs, err := stop()
		if err == nil || !strings.Contains(err.Error(), "clients[1].secret") || strings.Contains(err.Error()+logs, secret) {
			t.Errorf("run = %v, logs %q", err, logs)
		}
	})
}

func TestRunWarnsWhenAProviderHasNoClients(t *testing.T) {
	addr, _, _, stop := start(t, `{"provider":"custom","model":"qwen","base_url":"http://127.0.0.1:9/v1","shared_secret":"`+secret+`"}`)
	if code, _ := call(t, "GET", "http://"+addr+"/v1/status", secret, ""); code != http.StatusUnauthorized {
		t.Errorf("status with the old shared secret = %d, want 401", code)
	}
	logs, err := stop()
	if err != nil || strings.Count(logs, "no clients are configured: nobody can call the gateway") != 1 || strings.Contains(logs, secret) {
		t.Errorf("run = %v, logs:\n%s", err, logs)
	}
}

// The Ingress page listens next to the API. A connection from the test is not the
// Supervisor, so the page refuses it: what is checked here is the wiring, the
// guards themselves are tested in the gateway package.
func TestRunServesTheIngressPageOnItsOwnPort(t *testing.T) {
	addr, ingress, _, stop := start(t, `{"provider":"custom","model":"qwen",`+clients(`,"show_requests":true`)+`,"base_url":"http://127.0.0.1:9/v1"}`)

	for _, path := range []string{"/", "/app.js", "/app.css", "/api/log", "/nothing"} {
		if code, body := call(t, "GET", "http://"+ingress+path, "", ""); code != http.StatusForbidden || strings.Contains(body, "Home AI") {
			t.Errorf("ingress %s from a stranger = %d %s, want 403", path, code, body)
		}
	}
	// The secret opens nothing on the page's port, and the page is not on the API's port.
	if code, _ := call(t, "POST", "http://"+ingress+"/v1/choose", secret, `{}`); code != http.StatusForbidden {
		t.Errorf("choose on the ingress port = %d, want 403", code)
	}
	for _, path := range []string{"/", "/app.js", "/app.css", "/api/log"} {
		if code, _ := call(t, "GET", "http://"+addr+path, secret, ""); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
			t.Errorf("API port %s = %d: the page must not be served there", path, code)
		}
	}

	logs, err := stop()
	if err != nil {
		t.Errorf("run = %v", err)
	}
	// Both listeners are gone after one stop.
	for _, a := range []string{addr, ingress} {
		if c, err := net.DialTimeout("tcp", a, time.Second); err == nil {
			c.Close()
			t.Errorf("%s still accepts connections after the stop", a)
		}
	}
	if !strings.Contains(logs, "show_requests=true") || strings.Contains(logs, secret) {
		t.Errorf("the log must say whether the text is kept, and no secret:\n%s", logs)
	}
}

func TestRunStopsBothWhenTheIngressListenerFails(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ingressLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	apiAddr := ln.Addr().String()
	ingressLn.Close() // Serve on a closed listener fails at once

	done := make(chan error, 1)
	go func() {
		done <- run(context.Background(), ln, ingressLn, filepath.Join(t.TempDir(), "none.json"), filepath.Join(t.TempDir(), "limit.json"), slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("run returned nil although the ingress listener failed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run kept serving the API after the ingress listener failed")
	}
	if c, err := net.DialTimeout("tcp", apiAddr, time.Second); err == nil {
		c.Close()
		t.Error("the API listener is still open")
	}
}

func TestOwnAddress(t *testing.T) {
	for name, tc := range map[string]struct {
		host func() (string, error)
		want string
	}{
		"the bare hostname, no port":       {func() (string, error) { return "ha-box", nil }, "ha-box"},
		"a hostname that cannot be read":   {func() (string, error) { return "", io.ErrUnexpectedEOF }, ""},
		"an empty hostname is no hostname": {func() (string, error) { return "", nil }, ""},
	} {
		if got := ownAddress(tc.host); got != tc.want {
			t.Errorf("%s: ownAddress = %q, want %q", name, got, tc.want)
		}
	}
}

// The start-up log tells the installer what to enter in a client add-on: the bare
// hostname (a client adds the port itself) and, apart from it, the fixed port.
func TestRunLogsItsOwnAddress(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Skip("no hostname on this machine")
	}
	_, _, _, stop := start(t, `{"provider":"custom","model":"qwen","base_url":"http://127.0.0.1:9/v1",`+clients("")+`}`)
	logs, err := stop()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(logs, "clients reach this add-on at") != 1 || !strings.Contains(logs, "address="+host+" ") || !strings.Contains(logs, "port=8099") ||
		strings.Contains(logs, host+":8099") {
		t.Errorf("the log must name the bare hostname and the port apart, once:\n%s", logs)
	}
	t.Run("also when the add-on is off", func(t *testing.T) {
		_, _, _, stop := start(t, "")
		logs, err := stop()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(logs, "clients reach this add-on at") != 1 || !strings.Contains(logs, "port=8099") {
			t.Errorf("the log must name the address once:\n%s", logs)
		}
	})
}

// A stop while a provider call is still running (it may wait 60 s) is a normal stop:
// the call is cut off after the grace period, one warning says so, and run returns nil.
func TestRunStopWithACallInFlightIsNormal(t *testing.T) {
	old := shutdownGrace
	shutdownGrace = 100 * time.Millisecond
	t.Cleanup(func() { shutdownGrace = old })

	entered := make(chan struct{})
	cut := make(chan struct{}) // closed when the gateway has dropped the provider call
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body) // the server notices a dropped connection only once the body is read
		close(entered)
		select {
		case <-r.Context().Done():
			close(cut)
		case <-time.After(10 * time.Second): // a guard only: the test fails below
		}
	}))
	defer provider.Close()
	addr, _, _, stop := start(t, `{"provider":"custom","model":"qwen","api_key":"`+key+`",`+clients("")+`,"base_url":"`+provider.URL+`/v1"}`)

	choose := `{"fields":{"counterparty":"Bakkerij","communication":"","direction":"out"},"options":[{"id":"7","label":"Eten"}]}`
	go func() { // the caller; it ends with an error when the stop cuts the call
		req, _ := http.NewRequest("POST", "http://"+addr+"/v1/choose", strings.NewReader(choose))
		req.Header.Set("Authorization", "Bearer "+secret)
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the call never reached the provider")
	}

	logs, err := stop()
	if err != nil {
		t.Errorf("run = %v, want nil: a stop with a call in flight is a normal stop", err)
	}
	if strings.Count(logs, "was still running") != 1 || strings.Count(logs, "msg=stopped") != 1 {
		t.Errorf("the log must warn once and then say stopped:\n%s", logs)
	}
	if strings.Contains(logs, key) || strings.Contains(logs, secret) || strings.Contains(logs, "Bakkerij") {
		t.Errorf("the log holds a key, a secret or call text:\n%s", logs)
	}
	select {
	case <-cut:
	case <-time.After(5 * time.Second):
		t.Error("the call to the provider was not cut off by the stop")
	}
}

// Home Assistant sets none of the HOME_AI_* variables, so in the add-on every value stays fixed; a
// developer sets them to run the gateway on a PC. A blank value counts as not set.
func TestSettingsFromTheEnvironment(t *testing.T) {
	if got, want := settingsFrom(func(string) string { return "" }), (settings{":8099", ":8100", "/data/options.json", "/data/limit.json"}); got != want {
		t.Errorf("without variables the add-on keeps its fixed values: got %+v, want %+v", got, want)
	}
	env := map[string]string{"HOME_AI_ADDR": "127.0.0.1:8099", "HOME_AI_INGRESS_ADDR": " 127.0.0.1:18100 ",
		"HOME_AI_OPTIONS_FILE": `D:\x\options.json`, "HOME_AI_LIMIT_FILE": "  "}
	got := settingsFrom(func(k string) string { return env[k] })
	if want := (settings{"127.0.0.1:8099", "127.0.0.1:18100", `D:\x\options.json`, "/data/limit.json"}); got != want {
		t.Errorf("variables replace the values, a blank one does not: got %+v, want %+v", got, want)
	}
}

// The healthcheck asks the port of the API address on the loopback, whatever host the API is bound to.
func TestHealthTarget(t *testing.T) {
	for in, want := range map[string]string{":8099": "127.0.0.1:8099", "127.0.0.1:9000": "127.0.0.1:9000", "[::]:8099": "127.0.0.1:8099", "0.0.0.0:7": "127.0.0.1:7"} {
		if got, err := healthTarget(in); err != nil || got != want {
			t.Errorf("healthTarget(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := healthTarget("no-port"); err == nil {
		t.Error("an address without a port must be an error")
	}
}
