# Home AI

Home AI routes questions from other Home Assistant add-ons to the local or cloud model you assign. Each project has its own secret, request log and daily limit. A fresh install sends nothing. Existing Saldo clients keep working without any setup changes.

## Projects in the sidebar

Start Home AI and open **Home AI** in the sidebar as an administrator. The management page uses Supervisor Ingress (8100); clients use only port 8099.

- **Cloudmodellen:** enter one API key per provider. Checking or saving it requests the provider's model list without sending a prompt. This does not guarantee access to any particular model. A saved key supersedes the original key for that provider. Removing it disables the provider even after restart, without editing the HA options. Keep existing legacy options valid. Existing `custom` connections remain configured there.
- **Lokale modellen:** select *Installeren* beside a Qwen2.5 Instruct GGUF (0.5B or 1.5B). Check the detected CPU, engine, model and total download before choosing *Downloaden en installeren*. The first model needs a shared engine; subsequent models reuse it. Wait for *Geïnstalleerd* before assigning a model.
- **Projecten:** choose *Nieuw project*, set a stable ID, optional display name and daily limit. Choose the provider and model (exact model ID for a remote provider), and a task. Enable application access explicitly. Copy the one-time secret to your client. Generating a replacement invalidates the old one immediately for a sidebar-created project. For an HA client the generator only proposes a replacement: set it in both add-ons yourself.
- **MCP-adres van de toepassing** lets the model look things up in the application while it answers a question of that application. Leave it empty when the application has no MCP server; otherwise copy the address from the application's log. It must be on your own network. The application sends a token with each question, and Home AI returns it with every lookup, so the application knows whose data it may give; Home AI does not store the token or know the person. Before you fill it in:
  - Home AI sends what it looks up to the chosen model. With a cloud model it leaves your house. The application's documentation says what it can give.
  - With **Vragen en antwoorden tonen** on, every administrator of Home Assistant can read the questions, the answers and what the model asked for, also those of other people who use the application. The data that came back is not on the page.
  - Every call to the model counts towards the daily limit, and one question can take up to 5. A question takes at most 50 seconds.
  - Use a model that can call tools. Some newer OpenAI models do not accept tools the way Home AI asks for them; then the log says `provider returned status 400`. The small local models have not been tried with it.
  - Clear the address before you go back to version 0.2.3 or older, which will not start with it.
- **Systeemprompt** (chat only) holds the fixed rules for every answer: the role, the length, what is not allowed. It belongs to one function, so one application can have several, such as `chatbot`, each with its own model and rules. At most 4096 bytes. The application can add something per question, such as the date; that comes after your text. The test chat uses your text too. What the application's documentation suggests is a good start; with an empty prompt the model only has the rules that the application sends itself. The prompt does not decide which data a person can see, the application does. Clear it before you go back to version 0.2.4 or older, which will not start with it.
- **Denkniveau** and **Hoogstens tokens per antwoord** (cloud models and your own server) are set per model in the same dialog. Left at the default, Home AI asks Gemini 4 for the low thinking level and leaves other models to their own, and caps a chat answer at 1024 tokens (2048 for Gemini 4). Thoughts count towards that cap. Choose tasks have no cap. A higher level is slower and costs more, while Home AI still waits at most 60 seconds and still refuses a reply over 8192 bytes. A model that does not know the chosen level answers with an error (`provider returned status 400` in the log).
- To split a project, give the first assignment a feature ID and add other features as needed. Each needs its own model; the **Standaardfunctie** setting chooses an existing feature, not an extra model. Choose tasks require the application's built-in profile. An application may only use a task when **De toepassing mag dit model gebruiken** is ticked for it; this is off by default. A project secret grants every enabled task in that project, so do not share it across applications.
- **Aanvragen en test → Aanvragen** shows application calls for the project or one feature. **Testchat** lets an administrator chat directly with the assigned model, even for a choice task. This does not test the choice schema or grant the app chat access. Project tests use the unnamed route. The last three test exchanges may accompany a follow-up; transcripts exist only in that page, separately per project, feature and route. A settings change or restart starts a fresh conversation to prevent sending previous messages to a different destination. Tests count towards the same daily limit but are not in the request log.

**Existing Saldo:** leave `ai_host`, `ai_secret`, profile, `context`, `daily_limit`, `show_requests` and the HA client name unchanged. Sidebar display names do not change identity. After splitting, always keep a v1 choice feature; v2 may default to chat independently. A v1 model change takes effect only after restart. Restart **between syncs**: Saldo caches by provider/model at sync start and may reconsider earlier records when either identifier changes. Do not rename or remove the HA client behind a configured project: the gateway refuses inconsistent settings rather than remapping permissions.

## Local AI on this machine

No engine or weights are bundled. Only an administrator can start installation. Preparing the first confirmation or selecting **Instellingen → Lokale AI → Bijwerken** looks up release metadata on GitHub. Cancelling downloads no engine or weights. After confirmation Home AI downloads only the AMD64 or ARM64 engine for this machine from GitHub and any selected missing model from Hugging Face. These services see the network address and requested files, not your questions, secrets or provider keys.

Home AI verifies the signed engine description, size, SHA-256 and native startup before activation. It checks model size and SHA-256 separately. Allow space for both files, a new engine alongside the current one during updates, and backups. If installation fails, check connectivity, available space and whether there is an official signed build. Retry in the sidebar. A successful engine installation is reused even if the model download fails.

- **Instellingen → Lokale AI** shows the engine version, storage and assignments. Updates need confirmation. An active response blocks replacement. Before switching, Home AI loads each installed model and checks a one-token completion on the private socket using a fixed test message, never your questions. A failed update leaves the previous working version in place. Try again when idle.
- Remove all local assignments, including any v1 assignment still active until restart, before removing the engine. Removing it keeps the weights. If an upgrade or restore leaves verified GGUF files without a usable engine, choose **Engine installeren** beside an existing model. Only the engine downloads. Assignments stay in place, but local calls cannot run until it is ready.
- On restart, verification happens locally. One CPU worker uses a private socket and loads one model at a time. The first answer or a model switch can take longer. Inference never starts an installation, checks for updates or falls back to the cloud.

## Who is responsible for what
- **You, the installer,** own the provider choice, the key, the model, the list of clients, the `context` text you add to a client and the data your clients send. You accept the provider's terms. Each client add-on tells you what it sends; "What leaves your network" below is the checklist.
- **This add-on** keeps clients apart, validates the route and answer, and never writes keys, secrets or call text to its operational log.

## Installation for v1 clients such as Saldo
1. Install the client add-on first (for Saldo: Saldo 1.4 or newer).
2. In this add-on's **Configuration** tab fill in `provider`, `api_key` and `model` (see "Options"). Read "What leaves your network" below before you choose a provider.
3. Add one entry to `clients` for each client add-on (see "Clients"): a `name`, a `secret` (a long random text of at least 16 characters, different for every client) and the `profile` it asks with (for Saldo, `saldo-categorise`). The list is empty at first. If the tab shows it as a YAML editor instead of rows, write the entries there as a list; both ways save the same thing:

   ```yaml
   clients:
     - name: saldo
       secret: <random text>
       profile: saldo-categorise
   ```

   Replace `<random text>` with your own random text of at least 16 characters, a different one for every client. Home Assistant is expected to refuse a shorter secret when you save the options.
4. Enter the **same secret** in the client add-on's own options (for Saldo, `ai_secret`). The two must be equal: without that this add-on refuses every question of that client.
5. Start Home AI. Home Assistant applies the options only when an add-on starts, so **restart it after every change**. The **Log** tab shows `home-ai starting` with the provider and model (never the key) and one `client` line for each entry. If an option is wrong, for example a missing `api_key`, a client name with a space in it or two clients with the same name, the add-on stops and the log says which option (`clients[1].name`, never its value). A secret shorter than 16 characters is expected to be refused by Home Assistant itself when you save the options; the add-on checks it again at start as a second line of defence.
6. Tell the client where this add-on is. The add-on shows its own hostname in two places: in the header of its request page (**Home AI** in the sidebar, after "Adres van deze gateway") and in the start-up log line `clients reach this add-on at`, which also gives `port=8099`. Copy the hostname into the client add-on's host option (for Saldo, `ai_host`). The port is always 8099 and is not part of the hostname: Saldo adds it itself, so give it the hostname only. If another client asks for host and port in one option, follow its documentation and use port 8099.

   Home Assistant derives the hostname as `<repository-id>-home-ai`. The repository id is 8 hexadecimal characters taken from a hash of the repository URL, so it differs for every repository URL and you cannot work it out by hand: copy it from the page or the log. A copy installed from the local add-ons folder is `local-home-ai`. The hostname shown is what the container reports for itself; that this equals the name other add-ons resolve is checked on a real server, not guaranteed here.
7. Restart the client and check it. In Saldo, open Meer: the line "Categoriesuggesties" names your provider.

No port is published: only add-ons on Home Assistant's internal network reach Home AI. The request page (below) goes through Home Assistant's own Ingress, not through a published port.

## What leaves your network
Go through it before you choose a provider, and again when you change provider, model, client or address. This is your decision: you pick the provider and you accept its terms.
1. **What is sent.** For choices: the fields of the profile, offered options, fixed instruction and configured client `context`. For application chat: the message, and with an **MCP-adres** also what the model looks up in that application. For tests: the administrator's message and recent test exchanges on that route, never application history. Cloud models receive this data outside your network.
2. **What is masked.** Home AI does **not** mask: it cuts each text to the profile's length and sends the rest as it got it. Masking is the client's job, and the client documents it (for Saldo, see the data sheet below). A client that does not mask sends its text as it is.
3. **What is never sent.** Anything outside the list in point 1: no keys, no passwords, no other rows of the client's data. A client's secret never goes to the provider, and no client sees another client's text.
4. **Names of people cannot be masked.** Free text can hold a name or an address, and it leaves your network as written. Tell the people whose data is involved.
5. **Read the provider's terms and retention.** Who may keep or read what you send, for how long, and whether it trains models. For **Gemini**, use a project **with billing**: the terms of the free tier differ, so check them before you put real data through it.
6. **A server on your own network sends nothing out.** With `custom` and a `base_url` on your network, the text stays there. The status a client can read says whether the provider is outside your network, and a good client shows it.
7. **Each secret equals the client's own option.** Anyone who has a client's secret can ask this add-on questions at your cost, up to that client's `daily_limit` a day.
8. **Set a `daily_limit` you can live with, for every client.** It is a cost stop: when it is used up, that client waits until tomorrow. There is no total across clients: the sum of the clients' limits is the most the provider can bill you per day.
9. **Encrypt backups.** HA options contain legacy secrets and keys. Sidebar provider keys are also stored in private add-on data, not encrypted separately.

## Options
| Option | Meaning |
|---|---|
| `provider` | `gemini`, `openai` or `custom` (any OpenAI-compatible server). Empty leaves unconfigured legacy routes off; sidebar assignments are independent. |
| `api_key` | The key of your provider. Required for `gemini` and `openai`; for `custom` only when your server asks for one. Never written to the log. |
| `model` | The model name as your provider lists it. Required once a provider is chosen. Give a fixed version, not a moving alias such as `...-latest`: an alias changes the model without telling you. |
| `base_url` | `custom` only: the address of the server up to and including `/v1`, for example `http://ollama:11434/v1`. `gemini` and `openai` use their own fixed https address and ignore it. |
| `clients` | The add-ons that may ask questions, one entry each (see "Clients"). Empty at first: nobody can call. |

Keep the option ids a client sends short. Providers may limit a strict structured-output list of many long ids (for example OpenAI's strict mode limits the total length of an enum above 250 values). This is not verified against a provider; Saldo does not run into it, because its ids are short numbers.

### Plain http for a server on your own network
`custom` accepts `http://` only when the server is on your own network: a loopback or private IP address (`127.…`, `10.…`, `172.16.…` to `172.31.…`, `192.168.…`), a name without a dot (such as `ollama`) or a name ending in `.local`. Anywhere else the key and the text of the calls would cross the internet unencrypted, so the add-on refuses to start and asks for `https://`. A server reached through a VPN address that is not private (for example a `100.…` address) needs `https://` too.

## Clients
Each entry of `clients` is one add-on that may call Home AI.

| Field | Meaning |
|---|---|
| `name` | Required. 1 to 40 characters from `A-Z`, `a-z`, `0-9`, `_`, `.` and `-`; unique, capitals and small letters count as the same. It shows on the request page and in the log. Home Assistant checks only its length (1 to 40); the add-on checks the characters at start. Renaming a client starts a fresh count of its daily limit. |
| `secret` | Required. At least 16 characters, unique across the clients: a long random text, a different one for each client. It must equal the client's own option (for Saldo, `ai_secret`). It is the only thing between the other add-ons on your network and your provider key. Never written to the log. |
| `profile` | Required. What the client asks, one of the profiles below. You pick it here; the client cannot ask for another and cannot send instruction text. |
| `daily_limit` | Optional. The most questions this client may send to the provider per day, from 1 to 5000 (default 300). Every call that reaches the provider counts, answer or error. The count is kept per client in `/data/limit.json`, so a restart does not give a fresh day. |
| `show_requests` | Optional, off by default. On: the request page also shows the text of this client's calls (see "The request page"). |
| `context` | Optional, at most 500 characters. Your own words, added to the instruction for this client, for example what the options are about. They go to the provider with every question, so put no secret in it. |

Home Assistant does not check that names or secrets are unique, nor the characters of a name (it checks only the length of 1 to 40). Home AI does, at start, and stops with an error that names the entry (`clients[1].name`), never the value.

The **Configuration** tab may show `clients` as rows with add and remove buttons or as a YAML editor. Which one depends on your Home Assistant version and has not been verified; both save the same list.

## Profiles
A profile is a built-in bundle for one application: the fields a call carries, their length caps and the fixed instruction sent to the provider. A new application means a new profile in a new release of this add-on. That is deliberate: it keeps the add-on from being an open relay to your paid key. How a new application is added, on both sides, is written in [the guide for adding a client](https://github.com/BertVanBaelen/home-ai/blob/main/docs/adding-a-client.md), which you can hand to an AI.

### `saldo-categorise` (Saldo)
Saldo asks which of your budget categories fits a counterparty it has not seen before. The model picks one category or none, and Saldo shows it as a suggestion you accept or reject.
- **Fields sent:** `counterparty` and `communication` (each at most 200 characters; longer text is cut to 200, not refused) and `direction` (`in` for money received, `out` for money paid).
- **Options sent:** your category names with their numbers (the numbers are the ids).
- **Masked by Saldo before it sends:** IBANs, Belgian structured communications (`+++123/4567/89012+++` and the 12-digit forms), any run of 6 or more digits (card, account and reference numbers), e-mail addresses and amounts written like `45,00`.
- **Never sent:** the amount, the date, the IBAN of either side, the account, the user, the balance, notes, receipts and any other row.
- **Cannot be masked:** names of people in a counterparty or a communication.

## What a v1 client must do
The full text is section 9 of the [contract](https://github.com/BertVanBaelen/home-ai/blob/main/docs/contract-v1.md). In short, a client add-on:
1. **masks** sensitive text before it sends it, because Home AI does not mask;
2. **sends only the profile's fields**, never keys, passwords or fields "for context";
3. **treats the answer as untrusted:** it checks it against the ids it sent;
4. **shows you where the text goes:** the status says which provider is used and whether it is outside your network;
5. **stores nothing on 429, 502, 503 or 500** and treats 401 as a setup error;
6. **documents what leaves it:** its fields, its masking and the kind of provider, so you can decide.

## What the add-on promises for v1
The full text is section 10 of the [contract](https://github.com/BertVanBaelen/home-ai/blob/main/docs/contract-v1.md). In short:
1. **No text of a call on disk or in the log.** The log holds paths, status codes, counts and, for a failure, its kind. Call text exists only in memory, on the request page, for a client whose `show_requests` is on.
2. **No flow between clients.** Each call stands alone; nothing from one client's calls is used for another, and the status a client reads is about itself only.
3. **Fixed answer shapes.** An answer that is not one of the offered ids counts as "no answer".
4. **The key and the secrets never leave:** not in a response, an error, the log or the page.
5. **Only Home Assistant reaches the request page.**

## What it keeps and logs
- **On disk:** daily counters (`/data/limit.json`, one per client ID), sidebar settings, new secret verification hashes and provider keys (`/data/projects.json`), and explicitly installed weights, engine and signed metadata (`/data/models/`). No questions or answers.
- **In the log** (the **Log** tab): the start lines (provider and model, each client's name, profile and limit, and the hostname), then one line per request with the path, the status, the client's name once it is known and counts, for a lookup the names of the application's tools, and for a 500 or 502 the kind of failure (see "When something is wrong"); never the key, a secret or any text of a call.
- **In memory:** the last 200 calls of each client for the request page, and the figures since the add-on started. Their text is kept only for a client whose `show_requests` is on.

## The request page
**Home AI** shows the hostname below the projects. Open **Statistieken per project** to select a client and see today's count, durations, tokens and outcomes since startup, and the gateway-wide count of failed sign-ins. **Aanvragen en test** shows the latest 200 calls per project, newest first, with time, feature, actual model, duration, outcome and available token counts. The log refreshes every 10 seconds.

- **`show_requests` off (default):** a client's cards show no text. For a question that looked things up in the application they do show which tools were called, how long each took, the size of the result and whether it worked.
- **`show_requests` on for a client:** the cards of a choice also show the clipped fields, the option count and the result. Those of a chat show the question, the answer and the arguments of each lookup, up to 2000 characters each, and the whole system prompt: the one of the function and what the application added.
- **What a tool returned is never shown,** only its size: it is data of the person who asked, and other administrators can open this page.
- **The text lives in memory only, and only while the option is on.** It is never written to disk and never to the log, and it is gone when the add-on restarts or stops.
- **Only Home Assistant administrators see the page** (`panel_admin`), and the add-on answers nothing on that port except Home Assistant's own Supervisor.
- **Names of people in free text can appear on it.** With `show_requests` on, a person's name in a client's text shows up on this page. Switch it on to look into a problem, and off again afterwards.

## When something is wrong
- **Add-on stops right after start:** read the **Log** tab, it names the option (`api_key`, `model`, `base_url`, or an entry such as `clients[0].name`). A secret shorter than 16 characters should already be refused by Home Assistant when you save the options.
- **401:** the secret in the client is not the `secret` of its entry in `clients`, or the entry is missing. Make them equal and restart both add-ons. The page counts failed sign-ins at the bottom.
- **429:** that client's `daily_limit` is used up. It starts again tomorrow, or raise the limit and restart this add-on. Other clients are not affected.
- **502 with `mcp`, or "Fout bij toepassing" in the list:** Home AI could not look things up in the application. Check the **MCP-adres** of the project and the application's log. `status 401` in the log means that the application did not accept its own token.
- **499 in the log:** the application stopped waiting, for example because the person closed the question. The model calls until then count towards the daily limit. If it happens often, the application waits too short: a question can take 50 seconds.
- **502:** the provider did not answer or refused (a wrong key or model, a billing problem, a server that is down). The log names the kind of failure (for example `provider returned status 401`), never the provider's own words.
- **503:** no `provider` is chosen. Set one and restart the add-on.
- **Nothing at all (the client says unreachable and this add-on's log shows no request):** the client does not find this add-on. Check that Home AI is started and that the host option of the client equals the hostname on the request page and in the `clients reach this add-on at` log line, character for character and without a port (the port is always 8099). If the page shows "onbekend" instead of a hostname, the add-on could not read its own hostname: use the pattern in "Installation", step 6.
- **The request page is empty or does not open:** it fills as questions come in (a restart empties it), and only administrators see **Home AI** in the sidebar. Open it from the sidebar, not through another address: it answers nothing but Home Assistant's own proxy.

## Limits
- Per client: `daily_limit` from 1 to 5000 (default 300), counted per client and per local day. Renaming a client resets its count.
- There is no cap across clients: the sum of the clients' limits is the bound on the provider bill.
- A call body is at most 64 KiB, a list at most 500 options, an option label at most 200 characters; text over a profile's cap is cut to the cap. The add-on waits at most 60 seconds for the provider.

## Contract
The wire between a client and this add-on is written down in [contract v1](https://github.com/BertVanBaelen/home-ai/blob/main/docs/contract-v1.md): routes, errors, limits, profiles and what each side must do. Anyone who writes a client add-on builds against it.
