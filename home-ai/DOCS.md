# Home AI

Home AI suggests a category for a counterparty that Saldo has not seen before. After a bank sync, Saldo asks this add-on, the add-on asks the AI provider **you** choose (Gemini, OpenAI or any OpenAI-compatible server) and the answer shows up in Saldo's list of suggestions, where you accept or reject it with a tap. Saldo keeps working without it: when this add-on is off or down, only the status line in Saldo says so.

It is **off until you choose a provider**. A fresh install sends nothing anywhere.

## Installation
1. Install and start Saldo (1.4 or newer) first.
2. Fill in the **Configuration** tab of this add-on: `provider`, `api_key` and `model` (see "Options"), and a `shared_secret`: a long random text of at least 16 characters. Read "What leaves your network" below before you choose a provider.
3. Open Saldo's own **Configuration** tab and enter the same text as `ai_secret`. The two must be equal: without that this add-on refuses every question.
4. Start Home AI. The **Log** tab shows `home-ai starting` with the provider and model (never the key). If an option is wrong, for example a missing `api_key`, the add-on stops and the log says which option.
5. Restart Saldo and open Meer: the line "Categoriesuggesties" names your provider. Saldo finds this add-on by its hostname on Home Assistant's internal network, which starts like Saldo's own (see its **Info** tab) and ends in `-home-ai`. If Saldo does not find it, enter this add-on's hostname from its own **Info** tab as `ai_host` in Saldo's options.

No port is published: only add-ons on Home Assistant's internal network reach Home AI. The request page (below) goes through Home Assistant's own Ingress, not through a published port.

## What leaves your network
Go through it before you choose a provider, and again when you change provider, model or address. This is your decision, not Saldo's: you pick the provider and you accept its terms.
1. **What is sent, for every question.** The counterparty name and the communication, each masked as below and cut to 200 characters; whether the money came **in** or went **out**; and the category names with their numbers.
2. **What is masked, in the counterparty and in the communication.** IBANs, Belgian structured communications (`+++123/4567/89012+++` and the 12-digit forms), any run of 6 or more digits (card, account and reference numbers), e-mail addresses and amounts written like `45,00`.
3. **What is never sent.** The amount, the date, the IBAN of either side, the account, the user, the balance, notes, receipts and any other row.
4. **Names of people cannot be masked.** A counterparty can be a person, and free text can hold a name or an address. That text leaves your network as written. Tell the people whose payments are in Saldo.
5. **Read the provider's terms and retention.** Who may keep or read what you send, for how long, and whether it trains models. For **Gemini**, use a project **with billing**: the terms of the free tier differ, so check them before you put real data through it.
6. **A server on your own network sends nothing out.** With `custom` and a `base_url` on your network, the text stays there. Saldo's Meer screen says whether names and communications leave your network or not.
7. **The shared secret equals `ai_secret` in Saldo.** Anyone who has it can ask this add-on questions at your cost, up to `daily_limit` a day.
8. **Set a `daily_limit` you can live with.** It is a cost stop: when it is used up, the remaining rows wait until tomorrow.
9. **Encrypted backups.** The key and the shared secret sit in the options that Home Assistant backs up; see Saldo's "Backups and recovery".

## Options
| Option | Meaning |
|---|---|
| `provider` | `gemini`, `openai` or `custom` (any OpenAI-compatible server). Empty keeps the add-on off. |
| `api_key` | The key of your provider. Required for `gemini` and `openai`; for `custom` only when your server asks for one. Never written to the log. |
| `model` | The model name as your provider lists it. Required once a provider is chosen. Give a fixed version, not a moving alias such as `...-latest`: Saldo asks again when the model changes, and an alias would change it without telling you. |
| `base_url` | `custom` only: the address of the server up to and including `/v1`, for example `http://ollama:11434/v1`. `gemini` and `openai` use their own fixed https address and ignore it. |
| `shared_secret` | A long random text of at least 16 characters, equal to `ai_secret` in Saldo. Required once a provider is chosen; a shorter one stops the add-on at start. It is the only thing between the other add-ons on your network and your provider key, so do not pick a word. Never written to the log. |
| `daily_limit` | The most questions to the provider per day, from 1 to 5000 (default 300). The count is kept in `/data/limit.json`, so a restart does not give a fresh day. |
| `show_requests` | Off by default. On: the request page also shows the text of each question and answer (see "The request page"). Restart the add-on after a change. |

### Plain http for a server on your own network
`custom` accepts `http://` only when the server is on your own network: a loopback or private IP address (`127.…`, `10.…`, `172.16.…` to `172.31.…`, `192.168.…`), a name without a dot (such as `ollama`) or a name ending in `.local`. Anywhere else the key and the text of your bank rows would cross the internet unencrypted, so the add-on refuses to start and asks for `https://`. A server reached through a VPN address that is not private (for example a `100.…` address) needs `https://` too.

## What it keeps and logs
- **On disk:** only the daily counter (`/data/limit.json`): no database, no questions, no answers.
- **In the log** (the **Log** tab): the start line (provider and model), then one line per request with the path, the status and a count of categories; never the key, the shared secret or any text of a row.
- **In memory:** the last 200 calls for the request page below, and the figures since the add-on started. Their text is kept only while `show_requests` is on.

## The request page
**Home AI** in the Home Assistant sidebar shows what the add-on did: for each of the last 200 calls, newest first, the time, whether the money came in or went out, the outcome (answer, no category, rejected answer, daily limit reached, provider error, time-out), the model, the tokens in and out when your provider reports them (a dash when it does not) and how long the provider took. On top are the figures since the add-on started: questions today against `daily_limit`, the average and the slowest duration, the tokens, and how often each outcome happened, including wrong secrets and invalid questions, which are counted and not listed. It refreshes itself every 10 seconds while it is open.

- **`show_requests` off (default):** the page shows no text. Each card says "Tekst staat uit (show_requests)" where the question and the answer would be.
- **`show_requests` on:** each card also shows the counterparty and the communication exactly as Saldo sent them (so already masked, at most 200 characters each), how many categories were offered and the category the model picked.
- **The text lives in memory only, and only while the option is on.** It is never written to disk and never to the log, and it is gone when the add-on restarts or stops.
- **Only Home Assistant administrators see the page** (`panel_admin`), and the add-on answers nothing on that port except Home Assistant's own Supervisor.
- **Names of people in free text can appear on it.** Saldo cannot mask names, so with `show_requests` on a person's name in a counterparty or a communication shows up on this page. Switch the option on to look into a problem, and off again afterwards.

## When something is wrong
- **Add-on stops right after start:** read the **Log** tab, it names the option (`api_key`, `model`, `base_url` or `shared_secret`).
- **Saldo shows no "Categoriesuggesties" line on Meer** (and no error: the add-on is off, not ready or not found): check that it is started, that `provider` is set and that the two secrets are equal. Saldo's own **Log** tab gives the reason when the add-on cannot be reached or refuses the secret: one warning per sync round, `ai: add-on status unavailable`, with "unreachable" (stopped, or a wrong hostname: set `ai_host` in Saldo) or "returned status 401" (the two secrets differ).
- **Questions fail with 429:** `daily_limit` is used up; it starts again tomorrow, or raise it.
- **The request page is empty or does not open:** it fills as questions come in (a restart empties it), and only administrators see **Home AI** in the sidebar. Open it from the sidebar, not through another address: it answers nothing but Home Assistant's own proxy.
- **Questions fail with 502:** the provider did not answer or refused (a wrong key or model, a billing problem, a server that is down). The log says only that the provider failed, never why in the provider's words.
