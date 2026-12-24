# Changelog

## 0.2.5
- A chat function has a field **Systeemprompt** for the fixed rules of its answers. You find it at the project under **Bewerken**, and you can change it without a new version of the application. The test chat uses it too. Clear it before you go back to an older version: it refuses settings it does not know and will not start.
- **Aanvragen** shows a chat in parts: the question, the system prompt, the answer, and next to it the list of MCP calls with their arguments, duration and size and whether they worked. What a call returned is never shown. Texts are cut after 2000 characters instead of 200. As before, texts only show with **Vragen en antwoorden tonen** on.
- An application can send rules separately from the question, in the optional field `instructions` of `/v2/chat`, such as the language and the date. They come after the **Systeemprompt** of the function. Update Home AI before an application that uses it: an older version refuses the field.

## 0.2.4
- An application can let the model look things up in its own data while it answers a question. Fill in its address at the project under **MCP-adres van de toepassing**. The application decides per question whose data that is; Home AI only calls it during a question of that application. Every call to the model counts towards the daily limit, up to 5 per question. How to build the application's side is in `docs/mcp-for-apps.md` of the repository. Clear the address before you go back to an older version: it refuses settings it does not know and will not start.

## 0.2.3
- The thinking level (**Denkniveau**) and the most tokens per chat answer can be set per cloud model under **Model wijzigen**. Clear both before you go back to an older version: it refuses settings it does not know and will not start.
- Fix: a longer question to a Gemini 4 model (such as `gemini-4-hydrogen`) timed out or came back empty, because these models think at a high level by default. Home AI now asks them for the low level by default and gives a chat answer more room.
- Fix: chat with the newer OpenAI models was refused, because they no longer accept the token limit under its old name.

## 0.2.2
- The management page has icons, **Cloud** and **Lokaal** tags and explanation boxes, and its labels say what a setting does. The **Chat** button is now **Aanvragen en test**.
- A model change that waits for a restart now shows what to do, what happens afterwards and how to undo it.
- Deleting a local model or an API key asks for confirmation first.
- **Functie toevoegen** on a project with one model adds a second function next to it.
- A project that an application cannot use yet says so.
- Saving a cloud model name that the provider does not list shows a warning.

## 0.2.1
- Fix: 0.2.0 was built without the key that verifies the local AI engine, so **Lokale AI** reported no trusted engine and no local model could be installed. This version has the key.

## 0.2.0
- First version of Home AI, a shared AI add-on for Home Assistant. It started as the `saldo-ai` add-on of BertVanBaelen/Saldo (moved here from commit c7221d0). Projects and features can use Gemini, OpenAI, an OpenAI-compatible server or local AI.
- The first local model offers a signed llama.cpp engine for this machine only. Confirm the total download in **Lokale modellen**. Manage the shared engine under **Instellingen → Lokale AI**. Existing verified model files can be reused.
- **Off until you choose a provider, and it answers nobody until you add a client.** A fresh install sends nothing anywhere. Read "What leaves your network" in the Documentation tab before you pick a provider.
- Options: `provider`, `api_key`, `model`, `base_url` (`custom` only) and the list `clients`. Each client entry has a `name`, its own `secret` (at least 16 characters), a `profile`, and optionally a `daily_limit` (a cost stop, default 300 questions a day for that client, kept across restarts in `/data/limit.json`), `show_requests` and `context`. Names and secrets must be unique; the add-on checks that at start.
- The wire is contract v1 (`docs/contract-v1.md` with golden files in `contract/v1/`): `GET /healthz`, `GET /v1/status` (about the calling client only) and `POST /v1/choose` (pick one option from a list, or none), with fixed error codes. One profile is built in: `saldo-categorise`, which is what Saldo asks with.
- The add-on checks every answer itself: anything that is not one of the offered options counts as "no answer". Text longer than the profile's cap is cut to the cap. Plain `http://` is accepted for a `custom` server on your own network only. The key and the secrets never appear in the log or in an error; after the start lines the log holds counts and status codes only.
- No port is published: clients reach the add-on over Home Assistant's internal network.
- **Request page** ("Home AI" in the Home Assistant sidebar, through Ingress, administrators only): a selector for the client, its last 200 calls with the model, the answer, the tokens and the duration, a few figures on top, the hostname that clients enter for this add-on (the port is always 8099), and one count of failed sign-ins. The option `show_requests` (per client, off by default) adds the text of each call; that text is kept in memory only. See "The request page" in the Documentation tab.
- `saldo-ai` (0.1.0-dev, never released) is not upgraded: remove it, install Home AI, add a `clients` entry and copy the secret into Saldo's `ai_secret`.
- Run it on a PC for trying or developing: the optional variables `HOME_AI_OPTIONS_FILE`, `HOME_AI_LIMIT_FILE`, `HOME_AI_ADDR` and `HOME_AI_INGRESS_ADDR` replace the fixed `/data` paths and the two ports (the README shows how). The add-on in Home Assistant sets none of them, so nothing changes there.
- Documentation only: `docs/adding-a-client.md` is a guide, written for an AI to follow, for adding another application as a client (a new profile in the gateway and the client side in the other application). Nothing about the add-on's behaviour changes.
- Known limits: not yet checked on a real Home Assistant server (the hostname the add-on reports for itself, how the Configuration tab shows the `clients` list, and one real call through a billed key).
