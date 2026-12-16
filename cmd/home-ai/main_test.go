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
		io.WriteString(w, `{"choices":[{"message":{"content":"{\"categoryId\":\"7\"}"}}]}`)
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
	classify := `{"counterparty":"Bakkerij","communication":"","direction":"out","candidates":[{"id":7,"path":"Eten"}]}`
	if code, _ := call(t, "POST", base+"/v1/classify", "", classify); code != http.StatusUnauthorized {
		t.Errorf("classify without token = %d", code)
	}
	if code, body := call(t, "POST", base+"/v1/classify", secret, classify); code != http.StatusOK || body != `{"categoryId":7}` {
		t.Errorf("classify = %d %s", code, body)
	}
	// The cap of 1 is used up, and the count is on disk where the add-on keeps it.
	if code, _ := call(t, "POST", base+"/v1/classify", secret, classify); code != http.StatusTooManyRequests {
		t.Errorf("second classify = %d, want the daily limit", code)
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
	if code, _ := call(t, "POST", "http://"+ingress+"/v1/classify", secret, `{}`); code != http.StatusForbidden {
		t.Errorf("classify on the ingress port = %d, want 403", code)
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
