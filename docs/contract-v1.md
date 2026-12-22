# home-ai contract v1

**Status:** final text of contract v1. It describes the wire both sides build against: the gateway (the `home-ai` add-on) and any client (another add-on, today Saldo). It is derived from what `saldo-ai` 0.1.0-dev did, the gateway this repository was moved out of, and changes only what had to change to stop being Saldo-specific.

The contract lives in this one document, versioned by the path prefix `/v1/`, and both sides test against the same golden files (see sections 12 and 13).

## 1. Parties and transport

- **Client:** an add-on (or anything on the Home Assistant internal network) that has an entry in the gateway's `clients` option.
- **Gateway:** the home-ai add-on. One provider, one key, one model for all clients (the installer chooses them in the gateway's options).
- **Transport:** HTTP/1.1 with JSON bodies, `http://<gateway-host>:8099`, on the internal add-on network only. The port is not published on the host. Redirects are never followed by a client. The gateway host is entered by the installer in the client (Saldo: `ai_host`); the contract does not define discovery.
- **Timeouts:** the gateway waits at most 60 s for the provider; a client should wait at least 70 s for an answer and treat anything else as `provider` (see 5).

## 2. Versioning

- The major version is the path prefix (`/v1/`). `/v1/status` also reports `"contract": 1`.
- Inside v1 the gateway may **add** optional response fields, new task kinds (new paths, such as `/v1/extract`) and new profiles. A client **must ignore** response fields it does not know.
- The gateway **rejects** request fields it does not know (400 `bad_request`). A client therefore sends only the fields of the kind and profile it was set up for.
- Removing or re-meaning a field, or changing a status code, is a v2. A v2 is served next to v1 until the last known client has moved.

## 3. Authentication and client identity

- `Authorization: Bearer <secret>` on every `/v1/` call. `/healthz` needs nothing and returns no data.
- Each client has its own entry in the gateway's `clients` option: a `name` of 1 to 40 characters from `A-Za-z0-9_.-`, unique ignoring case, and a `secret` of at least 16 characters, unique across clients. The gateway refuses to start when two clients share a name or a secret, and says which option is wrong (never its value).
- The secret identifies exactly one client. The client entry decides everything the caller cannot choose at runtime: its **profile**, its daily limit and its place in the request log.
- The compare is constant-time and checks every client entry, so response time says nothing about which entry matched. A failed check is always `401 unauthorized` with `WWW-Authenticate: Bearer`. Failed attempts are counted, not throttled (the secret length is the gate; this is accepted, as in 0.1.0-dev).
- Rotating a secret means changing it in both add-ons and restarting both (Home Assistant applies options at start).

## 4. Routes

| Route | Auth | Purpose |
|---|---|---|
| `GET /healthz` | none | `{"status":"ok"}`, for the watchdog |
| `GET /v1/status` | client secret | what the gateway says about itself and about **the calling client only** |
| `POST /v1/choose` | client secret | pick one option from a list, or none (kind `choose`) |
| `POST /v1/extract` | client secret | **reserved**, not part of v1 until a client needs it (see 8) |

### 4.1 `GET /v1/status`

```json
{
  "contract": 1,
  "enabled": true,
  "ready": true,
  "provider": "gemini",
  "model": "gemini-2.5-flash-lite",
  "leavesNetwork": true,
  "client": "saldo",
  "profile": "saldo-categorise",
  "kind": "choose",
  "limit": { "perDay": 300, "usedToday": 12 }
}
```

- `enabled` is false when no provider is chosen; `ready` is true when a provider is chosen and the gateway accepts calls; whether this client's cap is used up is in `limit`. The first five fields are the ones Saldo reads today, unchanged. When no provider is chosen, `provider` and `model` are empty strings and `leavesNetwork` is false; the other fields keep their meaning.
- `leavesNetwork` is true when the provider is not on the local network. A client should show this to its user.
- `client`, `profile`, `kind` and `limit` describe the caller only. No call returns another client's name, profile, limit or content. `limit.perDay` is the client's cap (1 to 5000, default 300, set by the installer); `limit.usedToday` is what the client has used so far today.

### 4.2 `POST /v1/choose`

Request (body at most 64 KiB, exactly one JSON object, no unknown fields):

```json
{
  "fields":  { "counterparty": "BAKKERIJ […]", "communication": "bancontact", "direction": "out" },
  "options": [ { "id": "12", "label": "Boodschappen" }, { "id": "15", "label": "Wonen > Energie" } ]
}
```

- `fields`: exactly the field names the caller's profile defines, all present (`""` for nothing). Extra or missing names are `400`. A text longer than the profile's cap (in characters, that is Unicode code points) is **clipped** to the cap by the gateway: it is neither refused nor reported, and the provider sees the first cap characters only. A field with a fixed set of values (`direction` in `saldo-categorise`: `in` or `out`) is not clipped: any other value is `400`.
- `options`: 1 to 500 entries. `id` is a string of 1 to 64 characters from `A-Za-z0-9_.:-`, unique within the call, and never `none`. `label` is at most 200 characters; a longer label is `400`, it is not clipped. Saldo sends its category IDs as decimal strings.
- A client should keep its ids short. A provider may limit a strict structured-output list of many long ids (for example OpenAI's strict mode limits the total length of an enum above 250 values). This is **not verified against a provider**, and `saldo-categorise` does not run into it with its short numeric ids.

Response `200`:

```json
{ "choice": "12" }
```
or `{ "choice": null }` when no option clearly fits, or when the provider's answer was not one of the offered ids (the gateway rejects such an answer itself; the client sees the same `null`).

The client must still check that `choice` is one of the ids it sent. The gateway's check is the first net, not the only one.

## 5. Errors

Every error is `{"error": "<code>"}` with these codes and nothing else (never provider text, a key, a host or any text of the call):

| Status | `error` | Meaning | Client should |
|---|---|---|---|
| 400 | `bad_request` | unknown or missing field, a fixed-value field with another value, bad option list (including a label over 200 characters), body over 64 KiB, second JSON object | fix the code; do not retry |
| 401 | `unauthorized` | wrong or missing secret | tell the installer; do not retry in a loop |
| 403 | `wrong_kind` | the client's profile does not allow this kind. **Reserved: v1 never emits it** (a client's profile has exactly one kind, and there is one route per kind); a client may still treat a 403 as a setup error | fix the code or the profile |
| 429 | `daily_limit` | this client's cap for today is used up | stop for today, store **nothing** (not even "no answer"), try tomorrow |
| 502 | `provider` | the provider failed, timed out or was unreachable | store nothing, retry later |
| 503 | `off` | no provider is chosen | store nothing, check `/v1/status` |
| 500 | `internal` | the gateway failed | store nothing, retry later |

Text longer than the profile's cap is not an error (see 4.2): it is clipped.

A path or method that is not in section 4 gets the HTTP layer's own 404 or 405 (not JSON); a client only calls the routes of section 4.

## 6. Limits

- The cap counts every call that reaches the provider step, answer or error, per client and per local day. It lives in a small file per gateway (one counter per client name) and survives a restart. Renaming a client starts a fresh count; that is the installer's doing. The installer sets the cap per client: 1 to 5000, default 300.
- The gateway's own caps: body 64 KiB, 500 options, option labels 200 characters, field texts clipped to the profile's cap. A provider answer larger than 64 KiB is an error.
- There is no cap across clients. The sum of the client limits is the bound on the provider bill; the installer sets them.

## 7. Profiles and task kinds

A **kind** is code in the gateway: the request shape, the answer shape and its validation (`choose` today). A **profile** is a named bundle that belongs to one application: a kind, the input field names with their length caps, the option and token limits, and the instruction text sent to the provider. Profiles are built into the gateway and chosen **by the installer** in the client's entry; the caller never sends instruction text and cannot pick another profile.

v1 ships one profile:

| Profile | Kind | Fields | Notes |
|---|---|---|---|
| `saldo-categorise` | `choose` | `counterparty` (≤200), `communication` (≤200), `direction` (`in` or `out`) | options are budget categories; "in" is money received, "out" is money paid |

An installer may add a short `context` text to a client entry (at most 500 characters, set in the gateway's options, not by the caller). The gateway adds it to the instruction text as the installer's own words, before the fixed rules. All text from `fields` and `options` is always sent as data, with the instruction that it is never an instruction.

A new application means a new profile, which is a small gateway release. That is deliberate: it keeps the gateway from being an open relay to the owner's paid key. [The guide for adding a client](adding-a-client.md) walks through it; where it and this contract differ, this contract stays the authority.

## 8. `extract` (reserved, a sketch)

Would take `fields` as above and answer a JSON object whose keys, types and length caps come from the **profile** (for example `{ "date": "YYYY-MM-DD", "total": number }`), never from the caller. Free-text answer fields are capped and listed per profile. Not built, not promised, not part of v1.

## 9. What a client must do (and what the gateway cannot do for it)

The gateway does not mask. It **clips** text to the profile's cap (it does not refuse it) and sends the rest as it got it, so what a client sends beyond the cap is dropped and everything inside the cap reaches the provider unchanged. Therefore a client:

1. **Masks before sending** everything the application's own privacy rules call sensitive: for Saldo IBANs, structured communications, long digit runs, e-mail addresses and amounts. It must say in its own documentation what it masks and what it cannot (names of people in free text, for Saldo). Masking comes first, the clipping is only a length cap and not a privacy measure.
2. **Sends only the profile's fields.** Never keys, passwords, tokens, full account numbers, government IDs, nor fields "for context" the profile does not define.
3. **Treats every answer as untrusted:** checks `choice` against its own ids, and never uses provider text as anything but an id.
4. **Shows the installer where the data goes:** reads `leavesNetwork` and `provider` from `/v1/status` and shows them.
5. **Stores nothing on `429`, `502`, `503`, `500`**, and treats `401` as a setup error, not a "no answer".
6. **Documents what leaves its add-on** (fields, masking, provider category) in its own DOCS, so the installer can decide.

## 10. What the gateway promises

1. **No content on disk and none in logs.** Log lines hold the path, the status code, counts and, for a 500 or 502, a fixed phrase naming the kind of failure (for example `provider returned status 401`), never the provider's own words. Request text exists only in the in-memory request log, per client (the last 200 calls of each), and only for a client whose `show_requests` is on (default off). It is gone at a restart.
2. **No cross-client flow.** Each call is stateless; nothing derived from one client's content (examples, caches, lists) is used for another. The request log is kept per client. `/v1/status` shows the caller only.
3. **Fixed answer shapes.** Whatever the provider says outside the offered ids (or, for a later `extract`, outside the profile's schema) is rejected.
4. **The key and the secrets never leave:** not in a response, an error, a log line, or the Ingress page.
5. **Only the Supervisor reaches the request page** (Ingress port 8100); the API port has no page and no route that classifies without a secret.

## 11. How `saldo-ai` 0.1.0-dev maps to v1

| 0.1.0-dev | v1 |
|---|---|
| `POST /v1/classify` | `POST /v1/choose` |
| `counterparty`, `communication`, `direction` at the top | the same three names inside `fields` |
| `candidates: [{id: 7, path: "Wonen > Energie"}]` | `options: [{id: "7", label: "Wonen > Energie"}]` |
| `{ "categoryId": 7 }` or `{ "categoryId": null }` | `{ "choice": "7" }` or `{ "choice": null }` |
| one `shared_secret`, one `daily_limit` | one entry per client in `clients` |
| status without `contract`, `client`, `profile`, `kind`, `limit` | those five added; the old five unchanged |
| error `daily_limit`, `bad_request`, `unauthorized`, `provider`, `off`, `internal` | the same; `wrong_kind` is reserved and not emitted in v1 |
| text over the cap is clipped | the same, now stated for every profile field |

## 12. Golden files

The contract ships `contract/v1/*.json`: a request and its expected response (or error) for `GET /v1/status`, for `POST /v1/choose` and for every error code a client can provoke, including a hostile one (a counterparty that tries to give instructions; an option id `none`; an oversized field that is clipped, not refused). `/healthz` has no golden file (it takes no input and carries no data), nor have `internal` (a gateway fault no input provokes), `wrong_kind` (reserved) and `/v1/extract` (reserved). Each side tests only its own encoding and decoding against these files, with no code from the other side. The files are copied into each repository with a note of the contract version; a change to them is a change to this contract. The case format is described in `contract/v1/README.md`.

## 13. Conformance

The golden files are the executable form of this document: where they and the text above disagree, that is a defect to be fixed before a release, in one of the two, and fixing either is a change to the contract.

- **A gateway conforms** when, with a client `saldo` (profile `saldo-categorise`, cap 300) and a stub provider scripted by each case's `provider` and `state`, every case gets exactly its `status` and a `response` that is equal as JSON (key order and white space do not matter).
- **A client conforms** when it builds requests of the shape of the `request` bodies, reads each `response` as this document says (every status and error code, `choice` string or null, the status object with unknown fields ignored) and handles each status the way section 5 says. A client's tests use copies of the files, never the gateway's code.
- The files and this document carry one version, `v1`. A file is added when this document gains a rule a client or gateway can get wrong; a file is never changed to make an implementation pass.
