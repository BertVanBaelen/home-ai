# A guide for adding a client to Home AI: design

Status: approved by Bert on 2026-12-22 as part 4 of the Saldo 1.4.1 design (`docs/superpowers/specs/2026-12-22-saldo-1-4-1-design.md` in BertVanBaelen/Saldo). It lives here because it is about Home AI. Home AI stays `0.1.0-dev`.

## Why
Bert wants to put more applications on Home AI and have an AI do the work: "een soort van document om nieuwe clients te laten maken door ai voor andere applicaties". Today what a new application needs is spread over `profiles.go`, `config.yaml`, two translations, `DOCS.md`, contract sections 7 and 9, and the habits of the first client (Saldo). An AI handed only the code would miss the parts no test enforces: the masking duty, what a client may and may not send, how to prove conformance.

## Goals, non-goals, anti-goals
Goals
- One document, `docs/adding-a-client.md`, that an AI can be given together with the name of another application, and from which it can add a profile to Home AI and build the client side.
- The parts that are checked by a test say so, so the AI knows which failures are its own.
- The document cannot rot unnoticed: a test fails when it names a file that does not exist.

Non-goals
- No code in Home AI, no new profile, no new task kind (`extract` stays reserved and unbuilt), no change to contract v1, no image rebuild, no version bump.
- No generator or scaffold tool.

Anti-goals
- A guide that lets an AI make the gateway an open relay to the owner's paid key: it must not suggest caller-supplied instruction text, a free chat profile, or a profile shared between applications by default.
- A guide that treats masking as the gateway's job. It is the client's (contract section 9).
- Secret-looking example values (gitleaks, and a reader may paste them).

## Constraints
English. Where the guide and `docs/contract-v1.md` disagree, the contract wins, and the guide says so. Plain, numbered steps an AI can follow without the rest of any conversation.

## Approaches
- One document, two halves (gateway side, client side) plus a checklist and a prompt. Chosen: an AI follows one file, and the two halves share the decisions made first (fields, options, masking).
- Two documents, one per repository. Rejected: the client application is not in this repository, so its half would have to be handed over anyway, and the shared decisions would be written twice.
- A template repository or generator. Rejected: one profile is about 15 lines; a generator is more code than it saves.

## Design
`docs/adding-a-client.md` has these parts, in this order (the plan fixes their content):
1. How to use it, and that the contract wins.
2. The rules that do not bend.
3. Decide first: a worksheet of what the AI must settle before it writes anything.
4. Part A, the Home AI side: the profile and every place that must change with it.
5. Part B, the client side: the calls, the duties of contract section 9, the options, errors, and conformance with the golden files.
6. The installer's step: the `clients` entry.
7. A pass/fail checklist and what the AI hands back.
8. A prompt to give the AI.
9. The worked example: `saldo-categorise` and Saldo.

A test (`internal/gateway/guide_test.go`) checks that every file path the guide names in backticks exists and that the guide names the worked example.

## Checked how
A fresh reader follows the guide for an invented application in a scratch copy of the repository, writes the profile, its test and a client sketch, and runs the tests. What it had to guess is a gap in the guide and is fixed. Nothing from the scratch copy is committed.

## Left to the builder
The prose, and the exact wording of the checklist lines.
