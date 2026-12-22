# Home AI

Home AI is a shared AI add-on for Home Assistant. Your other add-ons ask it small questions, it asks **one** AI provider that you choose (Gemini, OpenAI or any OpenAI-compatible server) and checks the answer itself. The provider key lives in this one add-on only, and each client add-on has its own secret, daily limit and request log.

It is off until you choose a provider and add a client, so a fresh install sends nothing anywhere.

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

Good to know: the request page on port 8100 answers only Home Assistant's Supervisor, so a browser on your PC does not open it; use the calls above. A client dials port 8099 on the host name it is given, so a Saldo on the same PC (`ai_host` = `localhost`) reaches it only while `HOME_AI_ADDR` keeps port 8099, and Saldo asks only after a real bank sync (its demo mode never asks).

## Documentation
- [`home-ai/DOCS.md`](home-ai/DOCS.md): the installer's documentation (options, clients, what leaves your network, troubleshooting).
- [`docs/contract-v1.md`](docs/contract-v1.md): the wire between a client add-on and Home AI, with its golden files in [`contract/v1/`](contract/v1/). Read it to write a client.
- [`docs/adding-a-client.md`](docs/adding-a-client.md): how to add another application as a client (hand it to an AI).
- [`docs/real-server-check.md`](docs/real-server-check.md): what the owner checks on a real server before 0.1.0.

## License

MIT, see [LICENSE](LICENSE).
