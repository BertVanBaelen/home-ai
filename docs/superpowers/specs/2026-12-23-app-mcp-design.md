# Applications answer questions through their own MCP server: design

Status: approved by Bert on 2026-12-23. The Home AI part is built. It covers Home AI (this repository) and Kaleido, the first application. Kaleido's half is built in its own repository.

## Why

Bert wants to ask questions about what is in an application, inside that application, without every application writing its own conversation with a model. The application offers a few tools through MCP, Home AI runs the conversation. Kaleido is the test.

## Goals, non-goals, anti-goals

Goals
- A signed-in person asks a question in Kaleido and gets an answer based on their own journal only.
- Home AI does not know who asks and stores nothing about it.
- A second application only has to offer tools; the conversation with the model is built once, in Home AI.

Non-goals
- A chat in Home AI over applications, or any other way to use an application's MCP server. Home AI calls it only while a question of that same application is running.
- Claude, Home Assistant Assist or another MCP client connecting to an application. No OAuth.
- Tools that change something, conversation memory, streaming, MCP prompts and resources.
- Saldo, and contract v1. Both stay as they are.

Anti-goals (a failure even if it works)
- One person's data in another person's answer.
- The token in a prompt, a log, a file or an error.
- An application that decides which address Home AI calls.
- An MCP server that can be reached from the internet.

## Decided by Bert

- The application sends a token with the question. Home AI returns it with every MCP call, and the application knows from it who asked (his idea, 23 Dec).
- Only Home AI uses the MCP server, and only on request of the application.
- What leaves the house and who can read along is for the administrator to arrange. Home AI and the application show a warning.
- Kaleido is the first application.

## Approaches

1. **MCP with a token per question (chosen).** The person is known where the question starts, nothing is stored in Home AI, and a leaked token is soon worthless. The application needs a second, internal port.
2. **A fixed token per person, stored in Home AI.** Rejected: Home AI cannot tell who is typing, so it cannot pick the right token, and the tokens end up in its backups.
3. **The application runs the tools itself and Home AI only relays.** No MCP and no extra port, but every application then writes the same loop. Still the better choice if Kaleido were to remain the only one.

## One question, step by step

1. The person asks a question in Kaleido. Their session says who they are.
2. Kaleido makes a random token, remembers who it belongs to, and calls `POST /v2/chat` with the project secret, the message and the token.
3. Home AI asks the MCP address of that project for its tools, with the token.
4. Home AI sends the message and the tools to the model.
5. The model asks for a tool. Home AI calls it at the application, with the token, and gives the result to the model. This repeats until the model answers.
6. Home AI returns `{"reply":"..."}`, as today. Kaleido withdraws the token, also after an error or when the person stops.

## Part 1: Home AI

### The project
A project gets one optional setting, the MCP address, for example `http://<host>:8098/mcp`. The administrator fills it in on the management page; empty means off. The rules are those of `base_url` for `custom` (`presets.go`, `config.go`), with one difference: an address outside the own network is refused, also with https.

### The call
`POST /v2/chat` accepts one new optional field, `mcp_token`: 20 to 200 characters from `A-Za-z0-9_-`.

| Situation | Result |
|---|---|
| address set, no token | a chat without tools, as today |
| token sent, no address set | 403 `forbidden` |
| the application's MCP server is unreachable, refuses the token or answers something unusable | 502 `mcp` (new); if it happens before the first model call, nothing is counted |
| a tool reports an error, or the model asks for an unknown tool or sends unusable arguments | the model gets a short failure text and may go on |
| the daily limit is reached halfway | 429 `daily_limit` |

An older Home AI answers 400 to `mcp_token`, because it refuses unknown fields.

Added on 2026-12-24: a second optional field, `instructions`, is the application's system prompt, with the limits of `message`. The model gets it as a system message, with and without tools. The request page can then show the question by itself.

Also added on 2026-12-24, at the owner's request: a chat function has its own system prompt, set on the management page (`prompt` in `projects.json`, at most 4096 bytes). It comes first, `instructions` after it. The test chat uses it.

### The loop
- At most 5 model calls per question; the fifth forbids tools, so it ends with text: `tool_choice: "none"` for OpenAI and Gemini, no tools at all for an own server, because not every server knows `tool_choice`. At most 10 tool calls per question.
- Every model call counts towards the daily limit, because the limit is a cost stop. The hint at that field says that one question can then use up to 5.
- 50 seconds for the whole question, 10 for one MCP call. After 30 seconds the next model call forbids tools, so there is time left for an answer. The reason is the phone: a request to Kaleido goes through a Cloudflare Tunnel, and iPhones are reported to drop a request after about 60 seconds. If the test shows that this is too short, Kaleido starts the question and asks for the result separately; Home AI then only needs a longer limit.
- When the application hangs up, everything stops. The log gets a line with status 499 and the number of model calls, because those count.
- The model's message that asks for a tool goes back **unchanged**, with the fields Home AI does not know. Gemini 3 and newer add a signature to it and answer 400 when it is missing.
- **Models:** the test uses Gemini. Home AI speaks chat completions only, and OpenAI documents that some of its newer models do not take tools that way. Such a model answers with an error, which the log shows as `provider returned status 400`; the add-on documentation says so. A second wire format is not part of this.
- A tool result over 16 KiB is replaced by a text that says to ask for less. A tool list is unusable over 20 tools or 64 KiB, when it is empty or comes in parts, or with a name outside `[A-Za-z0-9_-]{1,64}`, which is what the providers accept.

### The MCP client
MCP revision 2026-07-28, written with the standard library like the rest of Home AI. That revision has no handshake and no sessions: every call is one POST with `Authorization: Bearer <mcp_token>`, the headers `MCP-Protocol-Version`, `Mcp-Method` and, for a tool, `Mcp-Name`, and the version and client capabilities in `params._meta`. Only `tools/list` and `tools/call` are used, the list is fetched for every question, and only text content is read.

Three deliberate differences from the standard, because both ends are ours: a bearer token agreed between the two instead of OAuth, only `application/json` answers (a `text/event-stream` answer is unusable), and no support for `x-mcp-header` in a tool's schema.

### Safety
- The token is in the `Authorization` header to the project's MCP address and nowhere else: not in what the model gets, the log, the request page, an error or a file.
- Redirects are not followed, so the token cannot travel on.
- The operational log gets the number of model calls and the names of the tools used, never arguments or results.
- The request page lists every call to a tool: name, duration, size of the result and what went wrong. The arguments are there only with "Vragen en antwoorden tonen" on, in memory. Results are never kept or shown. (Changed on 2026-12-24, after the first test: arguments were left out before.)
- The test chat has no person and therefore no token. It never uses tools, and says so for a project with an MCP address.

### Warnings on the management page
- At the MCP address, as soon as one is filled in: "Tijdens een vraag haalt Home AI gegevens op bij deze toepassing en stuurt die naar het gekozen model. Bij een cloudmodel verlaten ze je huis."
- When "Vragen en antwoorden tonen bij Aanvragen" is on and there is an MCP address: "Beheerders van Home Assistant kunnen de vragen, de antwoorden en wat het model opvroeg lezen, ook van andere gebruikers van de toepassing. De opgevraagde gegevens zelf staan er niet bij."

## Part 2: what every application must do
The full instructions, with a tested example server, are in `docs/mcp-for-apps.md`. In short:

- **Token:** random, at least 128 bits, a new one for every question, tied to one person, valid until the answer and never longer than 60 seconds. Keep only its hash, in memory. Never use a session cookie or a user id.
- **Who:** the person comes from the token only. No tool takes a user as an argument.
- **Tools:** read-only, small results, simple argument schemas, every argument checked. The model's arguments are untrusted input.
- **Port:** a separate internal one that is not in the add-on's `ports`. Never the port of the website.
- **Refuse** a missing, unknown or expired token with 401 on every method, and any request with an `Origin` header with 403, because Home AI never sends one.
- **Answer** `server/discover`, `tools/list` and `tools/call`.
- **Say** to the person, before the first question, where their data goes.

## Part 3: Kaleido

- **Options:** `ai_host` and `ai_secret`, both or neither. Without them there is no Ask page and the MCP port does not open.
- **MCP server:** port 8098, path `/mcp`, a second Fastify instance next to the website. At start the log shows the address to fill in in Home AI, made from the container's hostname.
- **Tools:**

| Tool | Arguments | Gives |
|---|---|---|
| `journal_days` | `from`, `to` (dates, at most 31 days) | up to 7 days: per day the status of every category, with "nacht ervoor" and "nacht erna" written out. Longer: per category the number of days per status and its 7 most recent bad days. Every status is marked good, bad or neither |
| `journal_links` | none | the links between categories over the last 90 days, or that there is none |

  Kaleido counts and judges, the model only words it, as decided in the Ask page design. The definitions of good, bad, nights and links come from there.
- **Instructions and message:** the fixed rules are the **Systeemprompt** of the function `chatbot` in Home AI, and Kaleido asks for that function. The language and today's date go in `instructions`, the question (at most 300 characters) in `message`. No journal data.
- **Page:** one input, the answer as plain text, a stop button, a line for every failure, and above the input: "Je vraag en de gegevens die nodig zijn voor het antwoord gaan naar Home AI. Gebruikt Home AI een cloudmodel, dan verlaten ze je huis. Wie Home Assistant beheert, kan je vragen mogelijk lezen."
- **Waiting:** the server waits 55 seconds for Home AI, the app 60.

### Relation to the Ask page design (Kaleido, `2026-12-23-ask-page-design.md`)
That design sends all data ahead in one message and leaves Home AI unchanged. If this design is approved:
- the parts "The message", "Constraints from Home AI" and the waiting times are replaced by this document;
- "the owner only" becomes every signed-in person, because each asks only about their own journal and sees the warning first;
- the look, buttons, charts and note cards stay, and come after the test. The test page above is the smallest version of it.

That document is not edited here: Kaleido has unfinished work open.

## My calls, to check
1. Everyone who can sign in to Kaleido may ask, not only the owner. They share the project's daily limit and the owner pays: at the default of 300 that is at least 60 questions a day together. There is no limit per person.
2. **Notes stay out of the first test.** The Ask page design allows them; a third tool can add them once the test shows that people stay separated.
3. One question may take up to 50 seconds and 5 model calls.
4. An MCP address outside the own network is refused.
5. OpenAI models that refuse tools over chat completions are not supported.

## Order
1. Home AI. It only adds something, so existing clients notice nothing.
2. Kaleido, from `main` after its work for several users is merged. On 23 Dec that work was not committed yet (`feat/users`).

Each gets its own plan. Versions and releases stay the owner's decision.

## Checked how
- **Home AI, automated,** with a fake model and a fake MCP server: the token is in no model request, log line or stored file; the model's tool message comes back unchanged; the limits on calls, size and time; every row of the error table; a redirect is refused; a chat without a token is unchanged.
- **Kaleido, automated:** two people with a question open at the same time each get their own data; an expired, withdrawn or made-up token gets 401; the website's port does not serve `/mcp`.
- **By hand on the real server:** two people ask the same question and get their own answer; port 8098 does not answer from the home network or through the public address; Gemini uses the tools and answers within the time, also on an iPhone. Whether the small local models can use tools, and fast enough, is not known, and is noted here as a result, not a requirement.

## Documents to update
Home AI: `docs/mcp-for-apps.md` (remove "designed but not built" and check it against the code), `docs/adding-a-client.md` (which today says that a chat client sends no other records), `README.md`, `home-ai/DOCS.md`, `home-ai/CHANGELOG.md`. Kaleido: the list in its Ask page design.

## Left to the builder
File layout, exact wording apart from the warnings, how the request page shows the tool names, and the wording of the tool descriptions.
