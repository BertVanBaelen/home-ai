# Contract v1: golden files

One file per case. Together they are the executable form of [`docs/contract-v1.md`](../../docs/contract-v1.md): the gateway replays them against its handler, a client checks its own encoding and decoding against them. All values are invented.

## Case format

```json
{
  "name": "choose_answered",
  "summary": "one line",
  "method": "POST",
  "path": "/v1/choose",
  "auth": "client",
  "request": { "fields": {}, "options": [] },
  "rawRequest": "...",
  "provider": { "answer": "15" },
  "state": { "off": true, "limitUsed": 12 },
  "status": 200,
  "response": { "choice": "15" }
}
```

| Key | Meaning |
|---|---|
| `name` | equals the file name without `.json`; `err_` cases are the non-200 ones |
| `method`, `path` | the call |
| `auth` | `client`: the Bearer secret of the client `saldo`; `wrong`: a Bearer secret no client has; `none`: no `Authorization` header |
| `request` | the JSON body, or `null` (a `GET`, or a case that uses `rawRequest`) |
| `rawRequest` | optional: the exact body as a string, sent instead of `request` (for a body that is not one JSON object) |
| `provider` | optional, gateway side only: what the stub provider does. `{"answer": "<text>"}` answers that text (`none`, an offered id, or anything else); `{"fail": true}` makes the call fail |
| `state` | optional, gateway side only: `off` means no provider is chosen; `limitUsed` is the number of calls the client has already used today |
| `status`, `response` | the expected HTTP status and JSON body. A response matches when it is equal as JSON; key order and white space do not matter |

A client ignores `provider` and `state`: they tell a gateway how to reach the case, not what a client sends or sees.

## Setup a gateway replay assumes

A client named `saldo` with profile `saldo-categorise` and a cap of 300 calls a day; a `custom` provider with model `test-model` on the local network (so `leavesNetwork` is false), or none when `state.off`. `state.limitUsed` is applied before the call: `status_ready` has used 12 of 300, `err_daily_limit` has used all 300.

## Using the files

- A client copies the files into its own repository, with a note of the contract version (`v1`) and the commit of this repository they come from, and tests against the copy. It never imports gateway code.
- A change to a file is a change to the contract: it goes with a change to `docs/contract-v1.md`, and one that changes what an existing case means is a v2 (document, section 2). A file is never edited to make an implementation pass.
- Every file is plain JSON with LF line ends and ends with a newline.
