// Package gateway is the home-ai gateway: it asks one OpenAI-compatible
// provider to pick one option for a caller and checks the answer itself.
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	maxAnswerBytes = 64 << 10 // cap on the provider's response body
	callTimeout    = 60 * time.Second
)

// Errors carry a fixed phrase or the HTTP status, never the key, the URL or
// any text of the row, because a provider (or its error page) may echo them.
var (
	errTimeout     = errors.New("provider timed out")
	errUnreachable = errors.New("provider unreachable")
	errTooLarge    = errors.New("provider answer too large")
	errUnreadable  = errors.New("provider answer unreadable")
)

// Option is one thing the provider may pick.
type Option struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// ChooseRequest is one question, and also the wire shape of POST /v1/choose.
type ChooseRequest struct {
	Fields  map[string]string `json:"fields"`
	Options []Option          `json:"options"`
}

// Usage is the token count the provider reports for one call. A count is nil
// when the response has none: the figures are statistics, never a requirement.
type Usage struct{ In, Out *int }

// Provider is one OpenAI-compatible chat completions endpoint.
type Provider struct {
	Name, BaseURL, Model, APIKey string
	LeavesNetwork                bool
	MaxTokens                    int          // cap on a chat answer, thoughts included; 0 is Home AI's own
	Effort                       string       // how long the model thinks, one of efforts; "" is Home AI's own
	Client                       *http.Client // nil gets the safe default client
	local                        *localModels
}

func newClient() *http.Client {
	return &http.Client{
		Timeout:       callTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func failure(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errTimeout
	}
	return errUnreachable
}

// count reads one token figure: nil unless raw is a whole number. A decode that
// fails halfway leaves a pointer to 0 behind, which would show as "0 tokens".
func count(raw json.RawMessage) *int {
	var n *int
	if json.Unmarshal(raw, &n) != nil {
		return nil
	}
	return n
}

// Choose asks the provider to pick one of r.Options for the profile's task and
// returns the id it picked, or "" for no answer. Whatever the provider says that
// is not exactly one of the offered ids (or "none") counts as no answer: the
// constrained output only helps accuracy, this check is the safety net. rejected
// tells such a refused answer (prose, a foreign id, an empty body) from the
// provider's own "none". The usage comes with every answer the provider gave
// (also one without choices, which is an error), and is empty on any other
// error. The caller has validated r against the profile.
func (p Provider) Choose(ctx context.Context, pr Profile, clientContext string, r ChooseRequest) (choice string, rejected bool, u Usage, err error) {
	if len(r.Options) == 0 {
		return "", false, Usage{}, nil
	}
	ids := make([]string, 0, len(r.Options)+1)
	for _, o := range r.Options {
		ids = append(ids, o.ID)
	}
	ids = append(ids, "none")

	// The installer's words come first, the profile's fixed rules after them. Nothing
	// the caller sent is in the system message.
	system := pr.Instruction
	if clientContext != "" {
		system = "Background from the installer: " + clientContext + "\n\n" + system
	}
	// The call text travels as JSON strings in one user message, so quotes, newlines
	// and instructions inside it stay data. The caps are applied here as well.
	var user bytes.Buffer
	enc := json.NewEncoder(&user)
	enc.SetEscapeHTML(false) // keep "Wonen > Energie" readable for the model
	if enc.Encode(ChooseRequest{Fields: pr.clipFields(r.Fields), Options: r.Options}) != nil {
		return "", false, Usage{}, errUnreadable
	}
	body, err := p.encode(map[string]any{
		"model": p.Model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": strings.TrimSpace(user.String())},
		},
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   "choice",
				"strict": true,
				"schema": map[string]any{
					"type":                 "object",
					"properties":           map[string]any{"choice": map[string]any{"type": "string", "enum": ids}},
					"required":             []string{"choice"},
					"additionalProperties": false,
				},
			},
		},
	})
	if err != nil {
		return "", false, Usage{}, errUnreadable
	}

	content, u, err := p.complete(ctx, body)
	if err != nil {
		return "", false, u, err
	}
	var ans struct {
		Choice string `json:"choice"`
	}
	if json.Unmarshal([]byte(content), &ans) != nil {
		return "", true, u, nil
	}
	if ans.Choice == "none" {
		return "", false, u, nil
	}
	for _, id := range ids[:len(ids)-1] {
		if ans.Choice == id {
			return id, false, u, nil
		}
	}
	return "", true, u, nil
}

type turn struct {
	Message string `json:"message"`
	Reply   string `json:"reply"`
}

func (p Provider) chat(ctx context.Context, instructions, message string, history []turn) (string, Usage, error) {
	var messages []map[string]string
	if instructions != "" {
		messages = append(messages, map[string]string{"role": "system", "content": instructions})
	}
	for _, pair := range history {
		messages = append(messages, map[string]string{"role": "user", "content": pair.Message}, map[string]string{"role": "assistant", "content": pair.Reply})
	}
	messages = append(messages, map[string]string{"role": "user", "content": message})
	body, err := p.encode(p.chatRequest(messages))
	if err != nil {
		return "", Usage{}, errUnreadable
	}
	answer, u, err := p.complete(ctx, body)
	if err == nil && !validReply(answer) {
		return "", u, errUnreadable
	}
	return answer, u, err
}

func validReply(answer string) bool { return strings.TrimSpace(answer) != "" && len(answer) <= 8192 }

func (p Provider) chatRequest(messages any) map[string]any {
	limit, field := p.MaxTokens, "max_tokens"
	if limit == 0 {
		limit = 1024
		if p.gemini4() {
			limit = 2048 // its thoughts count too, and they alone took over 800 at the low level
		}
	}
	if p.Name == "openai" {
		field = "max_completion_tokens" // OpenAI's reasoning models refuse max_tokens
	}
	return map[string]any{"model": p.Model, "messages": messages, field: limit}
}

func (p Provider) gemini4() bool {
	return p.Name == "gemini" && strings.HasPrefix(strings.TrimPrefix(p.Model, "models/"), "gemini-4")
}

// encode adds the thinking level. Without a chosen one Gemini 4 gets the low level,
// to stay inside callTimeout: its own default is high and it cannot stop thinking.
func (p Provider) encode(body map[string]any) ([]byte, error) {
	if p.Effort != "" {
		body["reasoning_effort"] = p.Effort
	} else if p.gemini4() {
		body["reasoning_effort"] = "low"
	}
	return json.Marshal(body)
}

func (p Provider) complete(ctx context.Context, body []byte) (string, Usage, error) {
	raw, u, err := p.message(ctx, body)
	if err != nil {
		return "", u, err
	}
	var m struct {
		Content string `json:"content"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return "", Usage{}, errUnreadable
	}
	return m.Content, u, nil
}

// message returns the model's message as the provider sent it: a message that
// asks for tools has to go back with every field, known to us or not.
func (p Provider) message(ctx context.Context, body []byte) (json.RawMessage, Usage, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, Usage{}, errUnreachable
	}
	req.Header.Set("Content-Type", "application/json")
	if p.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.APIKey)
	}
	client := p.Client
	if p.local != nil {
		select {
		case p.local.lease <- struct{}{}:
			defer func() { <-p.local.lease }()
		case <-ctx.Done():
			return nil, Usage{}, failure(ctx.Err())
		}
		client, err = p.local.runtime(ctx, p.Model)
		if err != nil {
			return nil, Usage{}, err
		}
	}
	if client == nil {
		client = newClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, Usage{}, failure(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, Usage{}, fmt.Errorf("provider returned status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes+1))
	if err != nil {
		return nil, Usage{}, failure(err)
	}
	if len(raw) > maxAnswerBytes {
		return nil, Usage{}, errTooLarge
	}

	// Unknown fields are ignored on purpose: providers add their own.
	var out struct {
		Choices []struct {
			Message json.RawMessage `json:"message"`
		} `json:"choices"`
		Usage json.RawMessage `json:"usage"`
	}
	// A body that is not a chat completion at all (a login page, a wrong URL), or one
	// without any choice, is an error, so it is retried later instead of stored as
	// "no answer". Prose or cut-off content inside a choice is a refused answer below.
	if json.Unmarshal(raw, &out) != nil {
		return nil, Usage{}, errUnreadable
	}
	// Best effort: a usage object in another shape costs the figure, not the answer.
	var tokens map[string]json.RawMessage
	json.Unmarshal(out.Usage, &tokens)
	u := Usage{In: count(tokens["prompt_tokens"]), Out: count(tokens["completion_tokens"])}

	if len(out.Choices) == 0 {
		return nil, u, errUnreadable
	}
	if out.Choices[0].Message == nil {
		return json.RawMessage("{}"), u, nil
	}
	return out.Choices[0].Message, u, nil
}
