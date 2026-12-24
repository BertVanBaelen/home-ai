package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const KindChat Kind = "chat"

const maxTokenLimit = 65536 // the most Gemini gives in one answer

// efforts are the thinking levels to choose from; "" leaves it to Home AI. Not every
// model knows every level: the provider refuses one it does not know.
var efforts = []string{"", "minimal", "low", "medium", "high", "xhigh"}

type Feature struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Kind     Kind   `json:"kind"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Allowed  bool   `json:"allowed"`
	// Chat only: a choice cut off halfway would count as "no answer".
	MaxTokens int    `json:"max_tokens,omitempty"`
	Effort    string `json:"reasoning_effort,omitempty"`
	Prompt    string `json:"prompt,omitempty"` // chat only: the administrator's rules for every answer
}

// system is the whole system prompt: the feature's own, then what the application
// adds to this one question, such as the date.
func (f Feature) system(added string) string {
	if f.Prompt == "" || added == "" {
		return f.Prompt + added
	}
	return f.Prompt + "\n\n" + added
}

// A root assignment never doubles as a fallback for named features.
type Project struct {
	ID           string    `json:"id"`
	Name         string    `json:"name,omitempty"`
	Profile      string    `json:"profile"`
	DailyLimit   int       `json:"daily_limit"`
	ShowRequests bool      `json:"show_requests"`
	Root         *Feature  `json:"root,omitempty"`
	Features     []Feature `json:"features,omitempty"`
	Default      string    `json:"default,omitempty"`
	V1           string    `json:"v1,omitempty"`
	MCPURL       string    `json:"mcp_url,omitempty"` // where the application offers its tools; "" is off
}

func (p Project) routes() []Feature {
	if p.Root != nil {
		return []Feature{*p.Root}
	}
	return p.Features
}

func (p Project) lookup(id string) (Feature, bool) {
	for _, f := range p.routes() {
		if f.ID == id {
			return f, true
		}
	}
	return Feature{}, false
}

type settings struct {
	Projects []Project                    `json:"projects"`
	Hashes   map[string][sha256.Size]byte `json:"hashes"`
	Keys     map[string]string            `json:"keys"`
}

type account struct {
	client  Client
	hash    [sha256.Size]byte
	project Project
	legacy  bool
	v1      Feature
	p       *Provider
	models  map[string]*Provider
	mcp     string // the project's MCPURL once checked
	log     *Log
}

// Only omission selects the administrator's default. Tests may chat with the
// assigned model without granting an application that permission.
func (a *account) resolve(id string, kind Kind) (Feature, *Provider) {
	if id == "" {
		id = a.project.Default
	}
	f, ok := a.project.lookup(id)
	if !ok || kind != "" && (!f.Allowed || f.Kind != kind) {
		return Feature{}, nil
	}
	return f, a.models[id]
}

// Publish complete snapshots only after validation and durable storage. A request
// keeps its account for its lifetime. No lock spans a provider call.
type Projects struct {
	mu       sync.RWMutex
	writes   sync.Mutex
	token    string
	path     string
	cfg      Config
	data     settings
	accounts []account
	logs     *Logs
	local    *localModels
}

func OpenProjects(path string, cfg Config) (*Projects, error) {
	s := &Projects{path: path, cfg: cfg, logs: NewLogs(LogSize, nil), token: randomSecret()}
	file, err := os.Open(path)
	if err == nil {
		defer file.Close()
		d := json.NewDecoder(file)
		d.DisallowUnknownFields()
		if d.Decode(&s.data) != nil || d.Decode(&struct{}{}) != io.EOF || s.data.Hashes == nil || s.data.Keys == nil {
			return nil, errors.New("invalid project settings")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		s.data = settings{Hashes: make(map[string][sha256.Size]byte), Keys: make(map[string]string)}
	} else {
		return nil, err
	}
	s.local = newLocal(filepath.Dir(path), catalog)
	s.accounts, err = s.build(s.data)
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Projects) Close() { s.local.close() }

func (s *Projects) key(d settings, name string) string {
	// An explicitly removed key must not reappear from HA options on restart.
	if v, exists := d.Keys[name]; exists {
		return v
	}
	if s.cfg.Provider == name {
		return s.cfg.APIKey
	}
	return ""
}

func (s *Projects) provider(d settings, f Feature) (*Provider, error) {
	if f.Provider == "local" && s.local.status(f.Model) != "" {
		return &Provider{Name: "local", Model: f.Model, local: s.local, BaseURL: "http://localhost/v1"}, nil
	}
	c := Config{Provider: f.Provider, Model: f.Model, APIKey: s.key(d, f.Provider)}
	if f.Provider == s.cfg.Provider {
		c.BaseURL = s.cfg.BaseURL
	}
	if f.Provider == "" || strings.TrimSpace(f.Model) == "" || strings.ContainsAny(f.Model, "\r\n") {
		return nil, errors.New("invalid model")
	}
	if f.Provider != "custom" && f.Provider != "openai" && f.Provider != "gemini" {
		return nil, errors.New("unknown provider")
	}
	if f.MaxTokens < 0 || f.MaxTokens > maxTokenLimit || !slices.Contains(efforts, f.Effort) {
		return nil, errors.New("invalid token limit or thinking level")
	}
	p, err := c.Build()
	if err != nil {
		return nil, err
	}
	p.MaxTokens, p.Effort = f.MaxTokens, f.Effort
	return p, nil
}

func (s *Projects) build(d settings) ([]account, error) {
	base, err := s.cfg.Build()
	if err != nil {
		return nil, err
	}
	var accounts []account
	for _, c := range s.cfg.Clients {
		f := Feature{Kind: KindChoose}
		if base != nil {
			f.Provider, f.Model = base.Name, base.Model
		}
		p := Project{ID: c.Name, Profile: c.Profile, DailyLimit: c.DailyLimit, ShowRequests: c.ShowRequests, Root: &f}
		accounts = append(accounts, account{client: c, hash: sha256.Sum256([]byte(c.Secret)), project: p, legacy: true})
	}
	seen := map[string]bool{}
	for _, p := range d.Projects {
		name := strings.ToLower(p.ID)
		if !clientName.MatchString(p.ID) || seen[name] {
			return nil, errors.New("invalid or duplicate project")
		}
		seen[name] = true
		i := slices.IndexFunc(accounts, func(a account) bool { return strings.EqualFold(a.client.Name, p.ID) })
		hash, managed := d.Hashes[p.ID]
		if i >= 0 {
			c := accounts[i].client
			if managed || c.Name != p.ID {
				return nil, errors.New("duplicate client")
			}
			p.Profile, p.DailyLimit, p.ShowRequests = c.Profile, c.DailyLimit, c.ShowRequests
			accounts[i].project = p
		} else {
			if !managed || hash == [32]byte{} || p.V1 != "" || p.DailyLimit < 1 || p.DailyLimit > maxDailyLimit || (p.Profile != "" && !knownProfile(p.Profile)) {
				return nil, errors.New("invalid managed project or missing HA client")
			}
			c := Client{Name: p.ID, Profile: p.Profile, DailyLimit: p.DailyLimit, ShowRequests: p.ShowRequests}
			accounts = append(accounts, account{client: c, hash: hash, project: p})
		}
	}
	hashes := map[[32]byte]bool{}
	names := map[string]bool{}
	for i := range accounts {
		a := &accounts[i]
		p := a.project
		name := strings.ToLower(strings.TrimSpace(p.Name))
		if name == "" {
			name = strings.ToLower(p.ID)
		}
		if names[name] || len(p.Name) > 240 {
			return nil, errors.New("invalid or duplicate project name")
		}
		names[name] = true
		if hashes[a.hash] {
			return nil, errors.New("duplicate secret")
		}
		hashes[a.hash] = true
		if a.mcp, err = mcpAddress(p.MCPURL); err != nil {
			return nil, err
		}
		if p.Root != nil {
			if p.Root.ID != "" || len(p.Features) != 0 || p.Default != "" || p.V1 != "" {
				return nil, errors.New("invalid root assignment")
			}
		} else if _, ok := p.lookup(p.Default); !ok {
			return nil, errors.New("missing default feature")
		}
		ids := map[string]bool{}
		a.models = make(map[string]*Provider)
		for _, f := range p.routes() {
			id := strings.ToLower(f.ID)
			if (p.Root == nil && !clientName.MatchString(f.ID)) || ids[id] || len(f.Name) > 240 || !(f.Kind == KindChat || f.Kind == KindChoose && knownProfile(p.Profile)) {
				return nil, errors.New("invalid feature or profile")
			}
			ids[id] = true
			if f.Prompt != "" && (f.Kind != KindChat || !validMessage(f.Prompt)) {
				return nil, errors.New("invalid system prompt")
			}
			if f.Provider == "" && base == nil && a.legacy && !seen[strings.ToLower(p.ID)] {
				continue
			}
			a.models[f.ID], err = s.provider(d, f)
			if err != nil {
				return nil, err
			}
		}
		old := s.find(p.ID)
		if a.legacy {
			v, ok := p.lookup(p.V1)
			if !ok || v.Kind != KindChoose {
				return nil, errors.New("a v1 choose route is required")
			}
			// Pin only the pair Saldo caches at batch start. New calls already
			// belong to the chosen v1 feature in the log. The old model keeps its own
			// thinking level: it may not know the one chosen for the new model.
			if old != nil && (v.Provider != old.v1.Provider || v.Model != old.v1.Model) {
				v.Provider, v.Model, v.Effort = old.v1.Provider, old.v1.Model, old.v1.Effort
			}
			a.v1 = v
			if v.Provider != "" {
				a.p, err = s.provider(d, v)
				if err != nil {
					return nil, err
				}
			}
		}
		if old != nil && old.client.ShowRequests == p.ShowRequests {
			a.log = old.log
		} else {
			a.log = NewLog(LogSize, p.ShowRequests)
		}
	}
	return accounts, nil
}

// The caller holds the store lock or is building the initial snapshot.
func (s *Projects) find(id string) *account {
	for i := range s.accounts {
		if s.accounts[i].client.Name == id {
			return &s.accounts[i]
		}
	}
	return nil
}

func randomSecret() string {
	var b [24]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func (s *Projects) create(p Project) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.find(p.ID) != nil {
		return "", errors.New("duplicate project")
	}
	d := s.data
	d.Projects = append(slices.Clone(d.Projects), p)
	d.Hashes = maps.Clone(d.Hashes)
	secret := randomSecret()
	d.Hashes[p.ID] = sha256.Sum256([]byte(secret))
	if err := s.publish(d); err != nil {
		return "", err
	}
	return secret, nil
}

func (s *Projects) rotate(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.find(id)
	if a == nil {
		return "", errors.New("unknown project")
	}
	secret := randomSecret()
	if a.legacy {
		// The owner must set this in both HA add-ons.
		return secret, nil
	}
	d := s.data
	d.Hashes = maps.Clone(d.Hashes)
	d.Hashes[id] = sha256.Sum256([]byte(secret))
	if err := s.publish(d); err != nil {
		return "", err
	}
	return secret, nil
}

func (s *Projects) put(p Project) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.find(p.ID)
	if a == nil {
		return errors.New("unknown project")
	}
	if a.legacy {
		p.Profile, p.DailyLimit, p.ShowRequests = "", 0, false
	}
	d := s.data
	d.Projects = slices.Clone(d.Projects)
	i := slices.IndexFunc(d.Projects, func(v Project) bool { return v.ID == p.ID })
	if i < 0 {
		d.Projects = append(d.Projects, p)
	} else {
		d.Projects[i] = p
	}
	return s.publish(d)
}

func (s *Projects) publish(d settings) error {
	for _, p := range d.Projects {
		for _, f := range p.routes() {
			if f.Provider == "local" && !s.local.ready(f.Model) {
				old := s.find(p.ID)
				if old == nil {
					return errors.New("local model not installed")
				}
				// Retain or revoke existing access even if weights went missing.
				prev, ok := old.project.lookup(f.ID)
				if !ok || prev.Provider != "local" || prev.Model != f.Model || prev.Kind != f.Kind || f.Allowed && !prev.Allowed {
					return errors.New("local model not installed")
				}
			}
		}
	}
	accounts, err := s.build(d)
	if err != nil {
		return err
	}
	if err = writePrivate(s.path, "projects-*.tmp", d); err != nil {
		return err
	}
	s.data, s.accounts = d, accounts
	s.token = randomSecret()
	return nil
}

func (s *Projects) authenticate(token string) *account {
	got := sha256.Sum256([]byte(token))
	s.mu.RLock()
	defer s.mu.RUnlock()
	match := -1
	for i, a := range s.accounts {
		match = subtle.ConstantTimeSelect(subtle.ConstantTimeCompare(got[:], a.hash[:]), i, match)
	}
	if match < 0 {
		return nil
	}
	return &s.accounts[match]
}

func (s *Projects) Handler(l *Limiter, log *slog.Logger) http.Handler {
	h := &handler{projects: s, l: l, log: log, logs: s.logs}
	return h.routes()
}

func (s *Projects) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.accounts)
}
