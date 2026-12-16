package gateway

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

// Preset builds the Provider for a provider name: gemini and openai pin their
// https host and ignore baseURL, custom takes any http(s) URL (a LAN server
// may use plain http). A model is always required.
func Preset(name, apiKey, model, baseURL string) (Provider, error) {
	if model == "" {
		return Provider{}, errors.New("model is required")
	}
	p := Provider{Name: name, Model: model, APIKey: apiKey, Client: newClient()}
	switch name {
	case "gemini":
		p.BaseURL, p.LeavesNetwork = "https://generativelanguage.googleapis.com/v1beta/openai", true
	case "openai":
		p.BaseURL, p.LeavesNetwork = "https://api.openai.com/v1", true
	case "custom":
		// No error wraps the parse failure: it would repeat the URL, which may hold a password.
		u, err := url.Parse(baseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return Provider{}, errors.New("base_url must be an http(s) URL without credentials, query or fragment")
		}
		p.BaseURL, p.LeavesNetwork = strings.TrimRight(baseURL, "/"), leavesNetwork(u.Hostname())
	default:
		return Provider{}, fmt.Errorf("unknown provider %q", name)
	}
	return p, nil
}

// leavesNetwork is false only for a loopback or private IP literal, a
// single-label name or a .local name: the places a LAN server lives.
func leavesNetwork(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return !ip.IsLoopback() && !ip.IsPrivate()
	}
	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".local")
}
