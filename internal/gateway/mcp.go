package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	mcpVersion  = "2026-07-28"
	mcpTimeout  = 10 * time.Second
	maxMCPBytes = 64 << 10 // cap on one answer of an application
	maxToolText = 16 << 10 // cap on what one tool call gives the model
	maxTools    = 20

	// One question of an application. The person waits for it on a phone, and those
	// drop a request after about a minute.
	maxModelCalls = 5
	maxToolCalls  = 10
	questionTime  = 50 * time.Second
	toolTime      = 30 * time.Second // after this the model has to answer
)

// What the model gets instead of a result.
const (
	toolRefused  = "The application refused this call. Check the arguments."
	toolEmpty    = "The tool returned no text."
	toolTooLarge = "The result is too large. Ask for less."
	toolUnknown  = "There is no such tool."
	toolNoObject = "The arguments must be a JSON object."
	toolSpent    = "Nothing more can be looked up. Answer with what you have."
)

var errMCPAddress = errors.New("invalid MCP address")

// errMCP ends a question: the application's MCP server cannot be used. Like the
// provider errors it carries a fixed phrase or a status, never the token, the
// address or any text of the application.
var (
	errMCP         = errors.New("application MCP server failed")
	errMCPTooLarge = fmt.Errorf("%w: answer too large", errMCP)
	errMCPRefused  = fmt.Errorf("%w: call refused", errMCP)
	errMCPUnusable = fmt.Errorf("%w: answer unusable", errMCP)
)

// toolName is what the providers accept as a function name; MCP itself allows more.
var toolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// mcpAddress checks the address of an application's MCP server; "" is off. The
// rules are those of a custom provider, and it has to be on the own network: a
// person's data and the token go there.
func mcpAddress(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	p, err := Preset("custom", "", "mcp", raw)
	if err != nil || p.LeavesNetwork {
		return "", errMCPAddress
	}
	return p.BaseURL, nil
}

// mcpClient reads from one application on behalf of one question: token is what
// the application sent along with it and says whose question it is.
//
// shortcut: it speaks one MCP revision and reads JSON answers only, extend it
// when an application that is not our own has to connect.
type mcpClient struct {
	url, token string
	http       *http.Client // must not follow redirects, or the token travels on
}

type mcpTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// tools asks what the application offers for this question.
func (m mcpClient) tools(ctx context.Context) ([]mcpTool, error) {
	raw, err := m.post(ctx, "tools/list", "", map[string]any{})
	if err != nil {
		return nil, err
	}
	var list struct {
		Tools      []mcpTool `json:"tools"`
		NextCursor string    `json:"nextCursor"`
	}
	if json.Unmarshal(raw, &list) != nil || len(list.Tools) == 0 || len(list.Tools) > maxTools || list.NextCursor != "" {
		return nil, errMCPUnusable
	}
	seen := map[string]bool{}
	for _, t := range list.Tools {
		if !toolName.MatchString(t.Name) || seen[t.Name] || !isObject(t.InputSchema) {
			return nil, errMCPUnusable
		}
		seen[t.Name] = true
	}
	return list.Tools, nil
}

// call runs one tool and returns the text for the model. A tool that reports an
// error or refuses the arguments gives text too: the model may try again. problem
// is one of the lookup constants, empty when the text is a result.
func (m mcpClient) call(ctx context.Context, name string, args json.RawMessage) (text, problem string, err error) {
	raw, err := m.post(ctx, "tools/call", name, map[string]any{"name": name, "arguments": args})
	switch {
	case errors.Is(err, errMCPRefused):
		return toolRefused, lookupRefused, nil
	case errors.Is(err, errMCPTooLarge):
		return toolTooLarge, lookupTooLarge, nil
	case err != nil:
		return "", lookupFailed, err
	}
	var result struct {
		Content []struct{ Type, Text string } `json:"content"`
		IsError bool                          `json:"isError"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return "", lookupFailed, errMCPUnusable
	}
	var texts []string
	for _, c := range result.Content {
		if c.Type == "text" {
			texts = append(texts, c.Text)
		}
	}
	text = strings.Join(texts, "\n")
	switch {
	case strings.TrimSpace(text) == "":
		return toolEmpty, lookupEmpty, nil
	case len(text) > maxToolText:
		return toolTooLarge, lookupTooLarge, nil
	case result.IsError:
		return text, lookupError, nil
	}
	return text, "", nil
}

// post makes one MCP call and returns its result. name is the tool, for tools/call.
func (m mcpClient) post(ctx context.Context, method, name string, params map[string]any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, mcpTimeout)
	defer cancel()
	params["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    mcpVersion,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return nil, errMCPUnusable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url, bytes.NewReader(body))
	if err != nil {
		return nil, errMCPUnusable
	}
	req.Close = true // the model thinks between two calls, long enough for the application to drop an idle connection
	req.Header.Set("Authorization", "Bearer "+m.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", mcpVersion)
	req.Header.Set("Mcp-Method", method)
	if name != "" {
		req.Header.Set("Mcp-Name", name)
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, unreachable(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMCPBytes+1))
	if err != nil {
		return nil, unreachable(err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusBadRequest {
		return nil, fmt.Errorf("%w: status %d", errMCP, resp.StatusCode)
	}
	if len(raw) > maxMCPBytes {
		return nil, errMCPTooLarge
	}
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &answer) != nil {
		return nil, errMCPUnusable
	}
	if isObject(answer.Error) {
		return nil, errMCPRefused
	}
	var result struct {
		ResultType string `json:"resultType"`
	}
	if resp.StatusCode != http.StatusOK || !isObject(answer.Result) || json.Unmarshal(answer.Result, &result) != nil ||
		(result.ResultType != "" && result.ResultType != "complete") {
		return nil, errMCPUnusable
	}
	return answer.Result, nil
}

func unreachable(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: timed out", errMCP)
	}
	return fmt.Errorf("%w: unreachable", errMCP)
}

func isObject(raw json.RawMessage) bool {
	var o map[string]json.RawMessage
	return json.Unmarshal(raw, &o) == nil && o != nil
}

// toolUse is what one question took. Lookups are the calls the application got,
// so their names are names it offered, never one the model made up.
type toolUse struct {
	Usage
	Calls   int // model calls
	Lookups []Lookup
}

func (u toolUse) names() string {
	var names []string
	for _, l := range u.Lookups {
		names = append(names, l.Tool)
	}
	return strings.Join(names, ",")
}

// chatWithTools answers message while the model may look things up with the tools
// of the application behind m. take is asked before every model call and ends the
// question with its own error. The token never reaches the model.
func (p Provider) chatWithTools(ctx context.Context, instructions, message string, m mcpClient, take func() error) (reply string, used toolUse, err error) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, questionTime)
	defer cancel()
	tools, err := m.tools(ctx)
	if err != nil {
		return "", used, err
	}
	offered, known := make([]any, len(tools)), make(map[string]bool, len(tools))
	for i, t := range tools {
		known[t.Name] = true
		offered[i] = map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": t.InputSchema,
		}}
	}
	var messages []any
	if instructions != "" {
		messages = append(messages, map[string]string{"role": "system", "content": instructions})
	}
	messages = append(messages, map[string]string{"role": "user", "content": message})
	left := maxToolCalls
	spent := func() bool { return left == 0 || time.Since(start) >= toolTime }
	for {
		if ctx.Err() != nil {
			return "", used, failure(ctx.Err())
		}
		if err := take(); err != nil {
			return "", used, err
		}
		used.Calls++
		req := p.chatRequest(messages)
		last := used.Calls == maxModelCalls || spent()
		hosted := p.Name == "openai" || p.Name == "gemini"
		if !last || hosted {
			req["tools"] = offered
		}
		if last && hosted {
			req["tool_choice"] = "none" // an own server may not know this, such as Ollama: it gets no tools instead
		}
		body, err := p.encode(req)
		if err != nil {
			return "", used, errUnreadable
		}
		raw, u, err := p.message(ctx, body)
		if used.Calls > 1 {
			u = Usage{In: sum(used.In, u.In), Out: sum(used.Out, u.Out)}
		}
		used.Usage = u
		if err != nil {
			return "", used, err
		}
		var answer struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string
					Arguments json.RawMessage
				} `json:"function"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(raw, &answer) != nil {
			return "", used, errUnreadable
		}
		if last || len(answer.ToolCalls) == 0 {
			if !validReply(answer.Content) {
				return "", used, errUnreadable
			}
			return answer.Content, used, nil
		}
		messages = append(messages, raw)
		for _, c := range answer.ToolCalls {
			args := c.Function.Arguments
			var quoted string // the usual form; some servers send the object itself
			if json.Unmarshal(args, &quoted) == nil {
				args = json.RawMessage(quoted)
			}
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			var text string
			switch {
			case spent():
				text = toolSpent
			case !known[c.Function.Name]:
				text = toolUnknown
			case !isObject(args):
				text = toolNoObject
			default:
				look := Lookup{Tool: c.Function.Name, Arguments: string(args)}
				began := time.Now()
				text, look.Problem, err = m.call(ctx, look.Tool, args)
				look.Millis = time.Since(began).Milliseconds()
				if look.Problem == "" || look.Problem == lookupError {
					look.Bytes = len(text)
				}
				used.Lookups = append(used.Lookups, look)
				if err != nil {
					return "", used, err
				}
			}
			left = max(left-1, 0)
			messages = append(messages, map[string]string{"role": "tool", "tool_call_id": c.ID, "content": text})
		}
	}
}

// sum is nil when either figure is missing: half a total would look like a whole one.
func sum(a, b *int) *int {
	if a == nil || b == nil {
		return nil
	}
	n := *a + *b
	return &n
}
