# Home AI

Home AI is a shared AI add-on for Home Assistant. Your other add-ons ask it small questions, it asks **one** AI provider that you choose (Gemini, OpenAI or any OpenAI-compatible server) and checks the answer itself. The provider key lives in this one add-on only, and each client add-on has its own secret, daily limit and request log.

It is off until you choose a provider and add a client, so a fresh install sends nothing anywhere.

## Add it to Home Assistant
1. In Home Assistant open **Settings > Add-ons > Add-on store**, then the three dots at the top right > **Repositories**.
2. Add `https://github.com/BertVanBaelen/home-ai` and close the dialog.
3. Find **Home AI** in the store, install it and read its **Documentation** tab before you choose a provider.

## Documentation
- [`home-ai/DOCS.md`](home-ai/DOCS.md): the installer's documentation (options, clients, what leaves your network, troubleshooting).
- [`docs/contract-v1.md`](docs/contract-v1.md): the wire between a client add-on and Home AI, with its golden files in [`contract/v1/`](contract/v1/). Read it to write a client.
- [`docs/real-server-check.md`](docs/real-server-check.md): what the owner checks on a real server before 0.1.0.
