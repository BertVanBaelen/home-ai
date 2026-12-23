# Application MCP in Home AI: Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Home AI lets a model use the read-only tools of an application while it answers a question of that application, with a token the application sent along.

**Architecture:** A project gets an MCP address. `POST /v2/chat` accepts `mcp_token`. With both, Home AI fetches the tools, runs a bounded loop between the model and the application, and returns the same `{"reply"}`. The MCP client and the loop live in one new file; the provider adapter only learns to hand back the raw message.

**Tech Stack:** Go standard library only. Plain JavaScript for the page.

**Spec:** `docs/superpowers/specs/2026-12-23-app-mcp-design.md`, Part 1. Kaleido (Part 3) gets its own plan in its own repository.

## Global Constraints

- Branch `feature/app-mcp`, from `main`. Commit, push and release only when the owner asks. `version` in `home-ai/config.yaml` stays.
- Contract v1, its golden files, `/v2/choose` and a chat without a token behave as before.
- The token appears in the `Authorization` header to the MCP address and nowhere else. Errors are fixed phrases or a status number, never text of the application, the model or a URL.
- Limits: 5 model calls, 10 tool calls, 20 tools, 50 s per question, no tools after 30 s, 10 s per MCP call, 16 KiB per tool result, 64 KiB per MCP answer.
- Each model call takes one from the daily limit, before the call.
- Warnings on the page: the two Dutch sentences of the spec, literally.

## Review Focus

1. The person stops: no further model call and no further use of the daily limit. Test in Task 3.
2. An application that hangs: 502 `mcp` after 10 s, not after 50 s. Test in Task 3.
3. A model that invents a tool name or sends arguments that are no object: it gets a failure text, and its invented text is not in the log. Test in Task 3 and 4.
4. A provider message with fields Home AI does not know (Gemini's signature): it goes back unchanged. Test in Task 3.
5. A project that comes from the Home Assistant options also keeps its MCP address after a restart. Test in Task 1.

---

### Task 1: The MCP address of a project

**Files:** Modify `internal/gateway/projects.go`, `internal/gateway/ui.go`. Test `internal/gateway/mcp_test.go` (new).

**Interfaces:** Produces `Project.MCPURL string` (`json:"mcp_url,omitempty"`), `account.mcp string` (checked address, `""` is off), `func mcpAddress(raw string) (string, error)` and `errMCPAddress` in `internal/gateway/mcp.go`. The page's API answers 400 `{"error":"mcp_address"}`.

- [ ] **Step 1: Test `TestMCPAddress`.** Accepted: `http://a0b1-kaleido:8098/mcp`, `http://192.168.1.5:8098/mcp`, `https://kaleido.local/mcp`. Refused: `http://example.com/mcp`, `https://example.com/mcp`, `http://8.8.8.8/mcp`, `ftp://app/mcp`, `http://u:p@app/mcp`, `http://app/mcp?x=1`, `app:8098/mcp`. A project keeps its address after `OpenProjects`, one from the HA options too; an empty address is not in the file; a refused one gives `mcp_address` and changes nothing.
- [ ] **Step 2:** `go test ./internal/gateway -run TestMCPAddress` fails to compile.
- [ ] **Step 3:** Implement. `mcpAddress` uses `Preset("custom", ...)` and refuses `LeavesNetwork`, so the address rules stay in one place. `build` fills `account.mcp`.
- [ ] **Step 4:** The test passes.

### Task 2: The MCP client

**Files:** Create `internal/gateway/mcp.go`. Test `internal/gateway/mcp_test.go`.

**Interfaces:** Produces
- `type mcpClient struct { url, token string; http *http.Client }`
- `type mcpTool struct { Name, Description string; InputSchema json.RawMessage }`
- `func (m mcpClient) tools(ctx context.Context) ([]mcpTool, error)`
- `func (m mcpClient) call(ctx context.Context, name string, args json.RawMessage) (string, error)`: the text for the model, also when the tool reports an error or refuses the arguments
- `errMCP`, wrapped by every failure that ends the question

- [ ] **Step 1: Test `TestMCPWire`** against an `httptest` server that checks the exact headers and `_meta` of `docs/mcp-for-apps.md`, part 6, for both methods.
- [ ] **Step 2: Test `TestMCPFailures`.** `errMCP`: refused connection, 401, 500, a redirect (its target gets no request), no JSON, `text/event-stream`, over 64 KiB, `resultType` `input_required`; for the list also: no tools, 21 tools, a `nextCursor`, a double name, a name outside `[A-Za-z0-9_-]{1,64}`, an `inputSchema` that is no object. Text for the model: `isError`, JSON-RPC error `-32602`, over 16 KiB, no text at all. No error contains the token, the address or the application's text.
- [ ] **Step 3:** Both fail. **Step 4:** Implement. **Step 5:** Both pass.

### Task 3: The loop

**Files:** Modify `internal/gateway/adapter.go`, `internal/gateway/mcp.go`. Test `internal/gateway/mcp_test.go`.

**Interfaces:**
- Consumes `mcpClient`.
- Produces `func (p Provider) message(ctx, body) (json.RawMessage, Usage, error)`, on which `complete` is built, and `func (p Provider) chatWithTools(ctx context.Context, message string, m mcpClient, take func() error) (string, toolUse, error)` with `type toolUse struct { Usage; Calls int; Names []string }`. `take` runs before every model call; its error ends the question and is returned as it is.

- [ ] **Step 1: Tests**
  - `TestToolLoop`: list, model asks, tool runs, model answers. The second request holds the user message, the model's message with an unknown field unchanged, and a `tool` message with the right `tool_call_id`. No request to the model contains the token. Usage is the sum.
  - `TestToolLoopBounds`: a model that always asks for a tool gets 5 calls, the fifth with `tool_choice` `none`; 11 tool calls in one answer run 10 and answer the last with a text; an empty final answer is `errUnreadable`.
  - `TestToolLoopModelMistakes`: unknown tool, arguments `[]`, `nope` and empty (empty means `{}`). The application is only called for the last.
  - `TestToolLoopTime` with `testing/synctest` and in-memory transports: a tool that hangs ends after 10 s with `errMCP`; after 30 s the next call has `tool_choice` `none`; after 50 s `errTimeout`; a cancelled context stops without another `take`.
- [ ] **Step 2:** They fail. **Step 3:** Implement. **Step 4:** They pass, and all existing adapter tests too.

### Task 4: `mcp_token` in `/v2/chat`, and the log

**Files:** Modify `internal/gateway/server.go`, `internal/gateway/reqlog.go`, `internal/gateway/ui.go` (`testChat` passes no client). Test `internal/gateway/mcp_test.go`, `internal/gateway/reqlog_test.go`.

**Interfaces:** Consumes `chatWithTools`. Produces `Entry.ModelCalls int` (`modelCalls`), `Entry.Tools []string` (`tools`), outcome `outMCP = "mcp_error"`, and 502 `{"error":"mcp"}`.

- [ ] **Step 1: Test `TestChatWithAppData`**, over HTTP with a fake model and a fake application:
  - the reply; the limiter counts the model calls; the log entry has the tool names and no result, argument or token, with `show_requests` on as well;
  - 400: `mcp_token` null, 19 or 201 characters, a space, twice; 403: a token without an address;
  - an address without a token: the model gets no tools and the application no request;
  - application down: 502 `mcp`, nothing counted, entry `mcp_error` that is not in the call figures; the limit reached halfway: 429;
  - the operational log contains the number of calls and the known tool names, and none of the token, question, reply, arguments, result or an invented tool name.
- [ ] **Step 2:** It fails. **Step 3:** Implement; `runChat` stays the one path for both kinds of chat. **Step 4:** All tests pass.

### Task 5: The management page

**Files:** Modify `internal/gateway/ui/app.js`. Test `internal/gateway/ui_test.go`.

- [ ] **Step 1:** Extend `TestUIPageShape`: a label for `outMCP`, both warnings of the spec, `mcp_url`, `mcp_address`. It fails.
- [ ] **Step 2:** In the project dialog: the field **MCP-adres van de toepassing** with the first warning; the second appears while the address is filled in and showing text is on. The daily-limit hint says that one question can then count up to 5 times. The test chat of such a project says that it does not use the application's data. A log card shows the tools used and the number of model calls. An own message for `mcp_address`.
- [ ] **Step 3:** The test passes. Look at the dialog in a browser.

### Task 6: Documentation

**Files:** Modify `docs/mcp-for-apps.md`, `docs/adding-a-client.md`, `README.md`, `home-ai/DOCS.md`, `home-ai/CHANGELOG.md`, the spec where the code differs from it.

- [ ] **Step 1:** `mcp-for-apps.md`: supported from the version after 0.2.3; tool names `[A-Za-z0-9_-]{1,64}`; the whole list in one answer. The others: remove "not supported yet", describe the setting, the token, the counting, the two warnings, and that the MCP address must be cleared before going back to an older version.
- [ ] **Step 2:** `go test ./...` passes.

### Task 7: The whole thing

- [ ] **Step 1:** `go vet ./...`, `gofmt -l .`, `go test ./... -count=1`; with `-race` where cgo is available.
- [ ] **Step 2:** Run the real Home AI program with the example server taken from `docs/mcp-for-apps.md` and a fake model. Two people ask at the same time and each get their own data.
- [ ] **Step 3:** A fresh reviewer reads the whole change against the spec. Fix what is right, then run Step 1 again.
