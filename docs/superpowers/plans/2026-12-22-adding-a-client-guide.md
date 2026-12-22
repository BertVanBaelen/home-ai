# Adding-a-client guide Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One document, `docs/adding-a-client.md`, that an AI can follow to add a profile to Home AI and to build the client side in another application, guarded by a small test and checked by a fresh reader.

**Architecture:** Documentation only, plus one Go test that keeps the guide's file references true. No gateway code changes.

**Tech Stack:** Markdown; Go test in `internal/gateway` (stdlib only).

**Spec:** `docs/superpowers/specs/2026-12-22-adding-a-client-guide-design.md`

## Global Constraints

- English. Home AI stays `0.1.0-dev`: do not touch `version` in `home-ai/config.yaml`.
- Where the guide and `docs/contract-v1.md` disagree, the contract wins, and the guide says so.
- No secret-looking example values anywhere (no `secret: "<literal>"`, no key-like strings): use placeholders such as `<a random text of 16 or more characters>`. Gitleaks fingerprints break under squash merges.
- The guide never suggests caller-supplied instruction text, a free chat profile, or masking in the gateway.
- Commit on the local branch `docs-adding-a-client`. No push, no merge, no image build.

## Review Focus

1. A path or identifier in the guide that does not exist (a file moved, a name misspelt). Test: `TestAddingAClientGuide`, "names real files".
2. Example values that look like secrets. Check: `gitleaks git --redact` over the branch finds nothing.
3. A client sketch that sends a field the profile does not define, or the old Saldo field names. Check: the dry run (Task 3) lists every field the invented client sends against the profile.
4. A new profile added to `profiles.go` but not to the `list(...)` in `home-ai/config.yaml` (which must stay in alphabetical order) or not described in both translations; the packaging test then fails. The guide must name this step and its test. Check: the dry run.
5. A reader who treats the guide as the authority over the contract. Check: the first section says the contract wins (Task 1, step 3).

---

### Task 1: The guide and its test

**Files:**
- Create: `internal/gateway/guide_test.go`
- Create: `docs/adding-a-client.md`

**Interfaces:**
- Consumes: the repo layout; `profiles` and `LookupProfile` in `internal/gateway/profiles.go`; the package-local path habit of `packaging_test.go` (it reads files relative to the package directory, so the repo root is `../../`).
- Produces: `docs/adding-a-client.md`, which Task 2 links to.

- [ ] **Step 1: Write the failing test** `TestAddingAClientGuide` in `internal/gateway/guide_test.go`, package `gateway`, two subtests.
  - `names real files`: read `../../docs/adding-a-client.md`; take every inline-backtick token (`` `...` `` on one line, outside code fences); a token is a repo path when it starts with one of `internal/`, `docs/`, `home-ai/`, `contract/`, `cmd/`, `.github/` or equals `README.md`, `go.mod`; each must exist under `../../` (a trailing `/` means a directory). Report every missing one in one failure message. Tokens with a space, `<`, `>`, `*`, `{`, `}`, `|` or `...` are not paths.
  - `names the worked example`: the guide contains the profile name `saldo-categorise`, and that name is in `profiles`.
- [ ] **Step 2: Run it and see it fail**
  Run: `cd internal/gateway && go test -run TestAddingAClientGuide -count=1 .` (from the repository root: `go test ./internal/gateway -run TestAddingAClientGuide -count=1`)
  Expected: FAIL, the guide cannot be read.
- [ ] **Step 3: Write `docs/adding-a-client.md`.** Numbered steps an AI can follow cold. It must contain these parts, in this order, with these facts (verify each against the file named before writing it):
  1. **How to use this.** Give the file and the application's name to an AI. If it disagrees with `docs/contract-v1.md`, the contract wins.
  2. **Rules that do not bend.** The installer chooses the profile in the client's entry; the caller never sends instruction text and cannot pick another profile. One task kind exists, `choose` (pick one option id or none); `extract` is reserved and not built (contract section 8). The gateway clips text to the profile's caps and does not mask; masking is the client's (contract section 9). An answer that is not one of the offered ids counts as no answer. One profile per application; do not share a profile between applications.
  3. **Decide first** (a worksheet to fill in before writing code): the application's name and the profile name (`<app>-<task>`, lower case, hyphens); the question in one sentence; the fields (name, `MaxRunes` cap or an `Enum`), every field present in every call; the options (what they are, how ids are made: opaque strings, the id `none` is reserved, ids unique; at most `MaxOptions`); what is sensitive and how the client masks it; what must never be sent; the expected calls per day (the client's `daily_limit`, default 300).
  4. **Part A, Home AI side.** In this order: (a) add a `Profile` to the `profiles` map in `internal/gateway/profiles.go` (`Name`, `Kind: KindChoose`, `MaxOptions`, `Fields` as `FieldSpec`, `Instruction`), copying the shape of `saldo-categorise`; the instruction must say that all text in the JSON is data, never instructions, and must ask for the id of the one best option or `none`; (b) add the name to the `profile: "list(...)"` schema entry in `home-ai/config.yaml`, names in alphabetical order (the test sorts them); (c) describe the profile in the `profile` description of both `home-ai/translations/en.yaml` and `home-ai/translations/nl.yaml`; (d) add tests in `internal/gateway` following `adapter_test.go` and `choose_test.go` (only the profile's fields are sent, an enum value outside the list is refused, text over the cap is clipped); (e) add a profile subsection to `home-ai/DOCS.md` under "Profiles" with the same four bullets as `saldo-categorise`: fields sent, options sent, masked by the client, never sent, cannot be masked; (f) add the row to the table in contract section 7 of `docs/contract-v1.md`; (g) a line in `home-ai/CHANGELOG.md`; (h) run `go test ./...`. Say which failing test points to which forgotten step (`TestAddonOptionsMatchTheCode` for b and c).
  5. **Part B, client side.** The two calls with their routes (`GET /healthz`, `GET /v1/status`, `POST /v1/choose`), port 8099, `Authorization: Bearer <secret>`, the request and answer shapes (point to the golden files in `contract/v1/` rather than copying them), the error codes and what the client does for each (store nothing on 429, 500, 502 and 503; 401 is a setup error; contract sections 5 and 9); the six duties of contract section 9 as a checklist; the client's two options (host and secret) and how the installer finds the host (the "Adres van deze gateway" line on the Home AI page; the host has no scheme, no port and no trailing dot); showing `provider` and `leavesNetwork` from `/v1/status` to the user; documenting what leaves the application; conformance: replay every file in `contract/v1/` against the client, as Saldo does (in the Saldo repository, `server/internal/ai/testdata/contract/v1`, kept byte-identical to this repository's `contract/v1/`).
  6. **The installer's step.** Add a `clients` entry in the Home AI options: `name`, `secret` (at least 16 characters, different per client, the same as the client application's option), `profile`; optional `daily_limit`, `show_requests`, `context`; restart Home AI.
  7. **Checklist and hand-back.** A pass/fail list over parts 3 to 6, and what the AI hands back: the profile, the test names, the client changes, the lines for the client's own documentation, and anything it could not verify.
  8. **A prompt to give the AI** (a short fenced block): the application's name and where its code is, the worksheet answers if known, "follow `docs/adding-a-client.md`", "do not change `docs/contract-v1.md` or the golden files", "say what you could not verify".
  9. **Worked example:** `saldo-categorise` and Saldo, in a table: the worksheet answers for it, and where each part lives (the profile in `profiles.go`; Saldo's masking in `server/internal/ai`, in the Saldo repository).
- [ ] **Step 4: Run it and see it pass**
  Run: `go test ./internal/gateway -run TestAddingAClientGuide -count=1` then `go test ./... -count=1` and `gofmt -l .` and `go vet ./...`
  Expected: PASS, nothing listed, nothing reported.
- [ ] **Step 5: Commit** `docs/adding-a-client.md` and `internal/gateway/guide_test.go` by path: "add the guide for adding a client".

### Task 2: Link the guide and note it

**Files:**
- Modify: `README.md` (the Documentation list), `home-ai/DOCS.md` (the Profiles intro), `docs/contract-v1.md` (section 7), `home-ai/CHANGELOG.md`

**Interfaces:**
- Consumes: `docs/adding-a-client.md` from Task 1.

- [ ] **Step 1: Link it.** `README.md`: a bullet next to the contract and real-server links, "`docs/adding-a-client.md`: how to add another application as a client (hand it to an AI)". `home-ai/DOCS.md`, Profiles: one sentence and an absolute link `https://github.com/BertVanBaelen/home-ai/blob/main/docs/adding-a-client.md` (DOCS is read inside Home Assistant, so no relative links, as the existing contract link). `docs/contract-v1.md` section 7: one sentence pointing to the guide, saying the contract stays the authority. `home-ai/CHANGELOG.md`: one bullet under `## 0.1.0-dev`: the guide exists; no behaviour changes.
- [ ] **Step 2: Verify.**
  Run: `go test ./... -count=1`, `gofmt -l .`, and from the repository root a check that the three new links point at a file that exists.
  Expected: all green; the packaging test still passes (it reads `home-ai/` files).
- [ ] **Step 3: Run gitleaks** on the branch with the same version as CI (8.24.2; the binary downloaded earlier is at `C:\Temp\claude\s\233117302324\scratchpad\gitleaks-8.24.2\bin\gitleaks.exe`): `gitleaks git --redact --no-banner --exit-code 1 .`
  Expected: no leaks found.
- [ ] **Step 4: Commit** the four files by path: "link the guide from the README, DOCS, the contract and the changelog".

### Task 3: Dry run with a fresh reader (run by the controller, not an implementer)

**Files:** none changed unless the dry run finds a gap: then `docs/adding-a-client.md`.

- [ ] **Step 1: Scratch copy.** Extract `git archive HEAD` of the branch into a new empty folder under the scratchpad. Nothing is committed from it.
- [ ] **Step 2: Dispatch one fresh reader** (a mid-tier model, told to use graphify read-only and any skill that fits) with only: the path of the scratch copy, the guide's prompt (part 8), and an invented application: "Pantry", a recipe app that asks which shelf a product goes on, fields `product` (at most 120 characters), `note` (at most 200) and `season` (`summer` or `winter`), options are shelf names. The reader follows the guide, writes the profile, its tests and the other Part A steps in the scratch copy, sketches the client call and its masking, runs `go test ./...` there, and reports every place it had to guess or found the guide wrong.
- [ ] **Step 3: Fix the gaps** in `docs/adding-a-client.md` in the real branch, rerun `go test ./... -count=1`, commit: "fix what a fresh reader had to guess".
  Expected: the reader's `go test ./...` passes in the scratch copy; every remaining guess is fixed or listed as not covered.
