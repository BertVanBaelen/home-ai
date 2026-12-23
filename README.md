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

The management page on port 8100 answers only Home Assistant's Supervisor, not a desktop browser. The gateway stores `projects.json` (which can contain provider keys) and `models/` beside the limit file. Use a private data directory. Client apps use port 8099. Saldo asks only after a real bank sync, never in demo mode.

## Optional local engine

The app image contains no llama.cpp executable, model weights or compiler. Cloud use and Saldo v1 need no local engine. On the first local installation the administrator confirms the Linux CPU build and model sizes. Only that architecture's signed engine is installed; other models share it. Inference and restarts work offline.

**First publication (maintainers):**

1. Create a dedicated Ed25519 signing key **outside the checkout** in a private directory. With OpenSSL 3: `openssl genpkey -algorithm ED25519 -out engine.pem`. Keep a protected backup. Set the repository Actions **variable** `ENGINE_PUBLIC_KEY` to the single line from `openssl pkey -in engine.pem -pubout -outform DER | openssl base64 -A` (use a binary-safe shell). This is the public key only.
2. Create the `engine-release` GitHub environment. Restrict deployments to the `main` branch only, require trusted reviewers, and set **its environment secret** `ENGINE_SIGNING_KEY` to the private PEM. Never expose it to a pull request, repository-wide job or Docker build. Protect `main` and review changes to the signing workflow.
3. After review on `main`, run **Local AI engine** there, or use its automatic run on changes to `engine/` or the workflow. Native AMD64 and ARM64 jobs build pinned llama.cpp and smoke-test it on Alpine with networking disabled. The separate publishing job signs the actual version, architecture, build number, byte size and SHA-256 of each output. It publishes `engine-v1-<run number>` as a prerelease with two binaries, their signed JSON descriptors and `LICENSE.txt`. It does not publish the app. Never replace a tag; start a new run for a new build.
4. Publish the add-on through its normal **Release** workflow with the same public variable set. For a local image, pass `--build-arg ENGINE_PUBLIC_KEY` with that variable exported. The key is compiled into the gateway; without it, local installs are disabled, so the Release workflow refuses to publish without a valid one. The app build does not fetch any engine. Keep the key stable across app releases: changing it invalidates older signatures, including on disk.

Later engine releases need no app rebuild while the `engine-v1` protocol, Linux ABI and key remain compatible. Keep both Alpine pins and runtime libraries compatible. Check installation, offline restart and a real inference on both supported machines before rollout. Never disable Home Assistant protection mode to make a binary run.

## Documentation
- [`home-ai/DOCS.md`](home-ai/DOCS.md): the installer's documentation (options, clients, what leaves your network, troubleshooting).
- [`docs/contract-v1.md`](docs/contract-v1.md): the wire between a client add-on and Home AI, with its golden files in [`contract/v1/`](contract/v1/). Read it to write a client.
- [`docs/adding-a-client.md`](docs/adding-a-client.md): v2 projects, choice and chat examples, and how to add a built-in choice profile.
- [`docs/mcp-for-apps.md`](docs/mcp-for-apps.md): how an application lets the model look things up through its own MCP server, and how it is registered.
- [`docs/real-server-check.md`](docs/real-server-check.md): what the owner checks on a real Home Assistant server.

## License

MIT, see [LICENSE](LICENSE).
