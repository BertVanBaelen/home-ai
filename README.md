# Home AI

Home AI is a shared AI add-on for Home Assistant. In the **Home AI** sidebar, assign a local llama.cpp model, Gemini, OpenAI or an existing OpenAI-compatible server to a project or to each of its features. Each project has its own secret, shared daily limit and private request log. Provider keys stay in Home AI.

A fresh install sends nothing. Existing Saldo installations keep their options and v1 choice contract. V2 choice and chat access must be enabled explicitly per assignment. Changing Saldo's v1 model requires a restart outside a sync.

## Add it to Home Assistant
1. In Home Assistant open **Settings > Add-ons > Add-on store**, then the three dots at the top right > **Repositories**.
2. Add `https://github.com/BertVanBaelen/home-ai` and close the dialog.
3. Find **Home AI** in the store, install it and read its **Documentation** tab before you choose a provider.

## Run it on your PC
For trying it or developing it. In Home Assistant none of this applies: the add-on sets none of these variables and keeps its fixed paths and ports.

1. Make `local-options.json` in this folder (git ignores `local-*.json`, so a key in it is never committed). The content is what Home Assistant would write for the options:
   ```json
   {"provider": "gemini", "api_key": "<your key>", "model": "<a model name your key can use>",
    "clients": [{"name": "saldo", "secret": "<at least 16 characters>", "profile": "saldo-categorise"}]}
   ```
2. Start it (PowerShell). Bind it to the loopback so nothing else on your network can reach it:
   ```powershell
   $env:HOME_AI_OPTIONS_FILE = "$PWD\local-options.json"
   $env:HOME_AI_LIMIT_FILE   = "$PWD\local-limit.json"
   $env:HOME_AI_ADDR         = "127.0.0.1:8099"
   $env:HOME_AI_INGRESS_ADDR = "127.0.0.1:8100"
   go run ./cmd/home-ai
   ```
3. Ask it from a second window, with the client secret from your options file:
   ```powershell
   $h = @{ Authorization = "Bearer <the client secret>" }
   Invoke-RestMethod http://127.0.0.1:8099/v1/status -Headers $h
   Invoke-RestMethod http://127.0.0.1:8099/v1/choose -Method Post -Headers $h -ContentType application/json -Body '{"fields":{"counterparty":"BAKKERIJ DE GRAANKORREL","communication":"bancontact","direction":"out"},"options":[{"id":"1","label":"Boodschappen"},{"id":"2","label":"Wonen > Energie"}]}'
   ```

The management page on port 8100 answers only Home Assistant's Supervisor, not a desktop browser. The gateway stores `projects.json` (which can contain provider keys) and `models/` beside the limit file. Use a private data directory. The Linux add-on image builds `llama-server`; a standalone Go build does not include that executable. Client apps use port 8099. Saldo asks only after a real bank sync, never in demo mode.

## Documentation
- [`home-ai/DOCS.md`](home-ai/DOCS.md): the installer's documentation (options, clients, what leaves your network, troubleshooting).
- [`docs/contract-v1.md`](docs/contract-v1.md): the wire between a client add-on and Home AI, with its golden files in [`contract/v1/`](contract/v1/). Read it to write a client.
- [`docs/adding-a-client.md`](docs/adding-a-client.md): v2 projects, choice and chat examples, and how to add a built-in choice profile.
- [`docs/real-server-check.md`](docs/real-server-check.md): what the owner checks on a real server before 0.1.0.

## License

MIT, see [LICENSE](LICENSE).
