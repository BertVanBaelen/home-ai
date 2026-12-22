"use strict";

// Every piece of text from the log goes into the page through textContent (see el):
// counterparties and communications can be written by strangers. Nothing here builds
// HTML from a string. All URLs are relative: Ingress serves the page under a base path.
// The styles are in app.css, linked from the page; no element gets a style from here.

const DASH = "–";
const nf = new Intl.NumberFormat("nl-BE");
const oneDecimal = new Intl.NumberFormat("nl-BE", { minimumFractionDigits: 1, maximumFractionDigits: 1 });
const timeFormat = new Intl.DateTimeFormat("nl-BE", {
  day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit",
});

// What each outcome is called, how it looks, and what the answer side of a card says.
const OUTCOMES = {
  answered: { label: "Antwoord", tone: "ok" },
  none: { label: "Geen optie", tone: "none", answer: "Het model koos geen optie." },
  rejected: { label: "Afgewezen antwoord", tone: "warn",
    answer: "Het antwoord was geen optie van de lijst en is genegeerd." },
  daily_limit: { label: "Dagelijkse limiet", tone: "warn", answer: "Niet gevraagd: de dagelijkse limiet is bereikt." },
  provider_error: { label: "Fout bij aanbieder", tone: "bad", answer: "De aanbieder gaf geen bruikbaar antwoord." },
  timeout: { label: "Time-out", tone: "bad", answer: "De aanbieder antwoordde niet op tijd." },
};
// A refused request is counted, never listed. A failed sign-in (401) is no client's:
// the page shows it once, for the whole gateway, in the footer.
const COUNTED = {
  bad_request: { label: "Ongeldige vraag (400)", tone: "warn" },
};
// How a field of a request is labelled, by the name the profile gives it (an unknown name is shown as it is).
const FIELD_LABELS = new Map([["counterparty", "Tegenpartij"], ["communication", "Mededeling"], ["direction", "Richting"]]);
const DIRECTIONS = new Map([["in", "Ontvangen"], ["out", "Betaald"]]);

// The client whose log is shown: "" until the first answer, then always one of the page's own list.
let current = "";

// el makes an element; text, when given, goes in as text and never as markup.
function el(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined && text !== null) n.textContent = text;
  return n;
}

function ms(n) {
  return n < 1000 ? nf.format(n) + " ms" : oneDecimal.format(n / 1000) + " s";
}

function when(iso) {
  const d = new Date(iso);
  return isNaN(d) ? DASH : timeFormat.format(d);
}

function tile(label, value, sub) {
  const t = el("div", "tile");
  t.append(el("div", "label", label), el("div", "value", value));
  if (sub) t.append(el("div", "sub", sub));
  return t;
}

function renderStats(s) {
  const counts = s.counts || {};
  const tiles = [
    tile("Vragen vandaag", nf.format(s.callsToday) + " / " + nf.format(s.dailyCap), "inclusief testchats"),
    tile("Gemiddelde duur", s.calls ? ms(s.avgMillis) : DASH, nf.format(s.calls) + " vragen sinds de start"),
    tile("Traagste", s.calls ? ms(s.maxMillis) : DASH, "sinds de start"),
    tile("Tokens", nf.format(s.tokensIn) + " in / " + nf.format(s.tokensOut) + " uit",
      s.noUsage ? nf.format(s.noUsage) + (s.noUsage === 1 ? " antwoord" : " antwoorden") + " zonder tokengegevens" : "sinds de start"),
  ];
  const outcomes = el("div", "tile wide");
  outcomes.append(el("div", "label", "Uitkomsten sinds de start"));
  const chips = el("div", "chips");
  for (const [key, o] of [...Object.entries(OUTCOMES), ...Object.entries(COUNTED)]) {
    const n = counts[key] || 0;
    chips.append(el("span", "chip " + (n ? "on " + o.tone : ""), o.label + " " + nf.format(n)));
  }
  outcomes.append(chips);
  tiles.push(outcomes);
  return tiles;
}

function renderAnswer(e, o) {
  const a = el("div");
  a.append(el("div", "k", "Antwoord"));
  if (e.outcome === "answered") {
    a.append(el("div", "big", e.answerLabel || DASH), el("div", "muted small", "optie " + (e.answerId || DASH)));
  } else {
    a.append(el("div", "text", o.answer || DASH));
  }
  return a;
}

// renderField is one labelled line of the request: the field's label, then its text.
function renderField(name, value) {
  const v = name === "direction" ? DIRECTIONS.get(value) || value : value;
  const line = el("div", "line");
  line.append(el("div", "label", FIELD_LABELS.get(name) || name), el("div", v ? "text" : "text muted", v || DASH));
  return line;
}

// renderQuestion shows the fields in the order of the client's profile (order, from the page data).
function renderQuestion(e, order) {
  const q = el("div");
  const f = e.fields || {};
  const n = e.options || 0;
  q.append(el("div", "k", "Vraag"), ...order.map((name) => renderField(name, f[name])));
  q.append(el("div", "muted small", n + (n === 1 ? " optie" : " opties") + " aangeboden"));
  return q;
}

function renderCard(e, showText, order) {
  const o = OUTCOMES[e.outcome] || { label: String(e.outcome), tone: "none" };
  const card = el("article", "card");
  const head = el("header");
  head.append(el("span", null, when(e.at)), el("strong", null, e.feature || "Project"), el("span", "badge " + o.tone, o.label));
  card.append(head);
  if (showText) {
    const qa = el("div", "qa");
    if (e.question) {
      qa.append(bubble("Toepassing", e.question, true), bubble("Antwoord", e.reply || o.answer));
    } else {
      qa.append(renderQuestion(e, order), renderAnswer(e, o));
    }
    card.append(qa);
  } else {
    card.append(el("p", "off", "Tekst staat uit (show_requests)"));
  }

  const hasTokens = e.tokensIn != null || e.tokensOut != null;
  const tokens = hasTokens
    ? (e.tokensIn != null ? nf.format(e.tokensIn) : DASH) + " in / " + (e.tokensOut != null ? nf.format(e.tokensOut) : DASH) + " uit"
    : DASH;
  const foot = el("footer", "foot");
  foot.append(
    el("span", null, "model " + (e.model || DASH)),
    el("span", null, "tokens " + tokens),
    el("span", null, "duur " + (e.outcome === "daily_limit" ? DASH : ms(e.millis || 0))),
  );
  card.append(foot);
  return card;
}

// renderPicker lists the clients in the selector and marks the shown one. The options
// are rebuilt only when the list changed, so a refresh does not close an open list.
function renderPicker(names, chosen) {
  const sel = document.getElementById("client");
  if (names.join("\n") !== Array.from(sel.options, (o) => o.textContent).join("\n")) {
    sel.replaceChildren(...names.map((n) => el("option", null, n)));
  }
  sel.value = chosen;
  document.getElementById("pick").hidden = names.length === 0;
}

function render(data) {
  const names = data.clients || [];
  renderPicker(names, data.client || "");
  document.getElementById("address").textContent = data.address || "onbekend";
  // The sentence in the page says what to do with a hostname; without one it points to the documentation.
  if (!data.address) document.getElementById("addrhint").textContent = "Zie de documentatie, stap 6, voor de hostnaam.";
  document.getElementById("authfailed").textContent =
    "Mislukte aanmeldingen: " + nf.format(Number(data.authFailed) || 0) + " (alle clients samen, sinds de start)";
  document.getElementById("stats").replaceChildren(...(names.length ? renderStats(data.stats) : []));
  const entries = (data.entries || []).filter(e => !scope || e.feature === scope);
  const order = data.fieldOrder || [];
  document.getElementById("list").replaceChildren(
    ...(entries.length
      ? entries.map((e) => renderCard(e, data.showText, order))
      : [el("p", "muted", "Nog geen aanvragen sinds de herstart.")]),
  );
}

let logSequence = 0;
async function load() {
  const sequence = ++logSequence;
  const notice = document.getElementById("notice");
  const asked = current;
  try {
    const r = await fetch("./api/log" + (asked ? "?client=" + encodeURIComponent(asked) : ""), { cache: "no-store" });
    if (sequence !== logSequence) return;
    if (!r.ok) {
      // Not a client of this add-on (any more): the next refresh shows the first. Only for the request that is
      // still the current one: a late 400 for an earlier choice must not wipe a newer one.
      if (r.status === 400 && asked === current) current = "";
      throw new Error("status " + r.status);
    }
    const data = await r.json();
    if (sequence !== logSequence || asked !== current) return;
    current = data.client || "";
    render(data);
    notice.textContent = "";
    document.getElementById("updated").textContent = "Bijgewerkt om " + new Date().toLocaleTimeString("nl-BE");
  } catch (err) {
    if (sequence === logSequence) notice.textContent = "Vernieuwen mislukt (" + err.message + ").";
  }
}

const byId = id => document.getElementById(id);
const panel = byId("panel"), dialog = byId("dialog"), editor = byId("editor");
const tabs = ["projects", "local", "cloud", "settings"];
let state, page = "projects", scope = "", revision = 0;
const providers = { openai: "OpenAI", gemini: "Google Gemini", local: "Lokaal", custom: "Eigen server" };
const errors = {
  refresh: "De instellingen zijn gewijzigd. Vernieuw de pagina en probeer opnieuw.",
  not_saved: "Niet opgeslagen. Controleer unieke namen en ID’s, de modelkeuze, het profiel en de beschikbare opslag.",
  provider: "Controleer de sleutel, de verbinding en of de aanbieder nog in gebruik is.",
  daily_limit: "De daglimiet van dit project is bereikt.",
  off: "Er is nog geen model beschikbaar.",
  bad_request: "Ongeldige invoer of te lang bericht.",
  engine: "Geen geverifieerde engine gevonden. Controleer de internetverbinding en of er een officiële build beschikbaar is.",
  current: "De nieuwste engine is al geïnstalleerd.",
  plan: "De installatiegegevens zijn verlopen of gewijzigd. Open het overzicht opnieuw.",
  busy: "Lokale AI is in gebruik. Probeer opnieuw zodra de lopende taak klaar is.",
  assigned: "Wijzig eerst alle lokale toewijzingen, ook de actieve v1-keuze.",
  no_space: "Onvoldoende opslagruimte. Maak ruimte vrij en probeer opnieuw.",
};
const readyModels = () => state.engine.build ? state.local.filter(m => m.status === "installed") : [];
const routes = p => p.root ? [p.root] : p.features;
const route = (p, id) => routes(p).find(f => f.id === (id || p.default || ""));
const titleOf = item => item.name || item.id;
const target = f => {
  if (!f?.provider) return "Geen model";
  const kind = f.provider === "local" ? "Lokaal" : f.provider === "custom"
    ? (state.custom.external ? "Eigen server · extern" : "Eigen netwerk") : "Cloud · " + providers[f.provider];
  return kind + " · " + f.model;
};

function block(cls, ...children) {
  const n = el("div", cls);
  n.append(...children);
  return n;
}

function button(text, action, cls = "outline") {
  const b = el("button", cls, text);
  b.type = "button";
  b.addEventListener("click", action);
  return b;
}

function heading(title, text, ...actions) {
  panel.append(block("row title", block("", el("h1", "", title), el("p", "", text)), ...actions));
}

function showDialog(title, ...children) {
  byId("dialogtitle").textContent = title;
  byId("problem").textContent = "";
  editor.replaceChildren(...children);
  if (!dialog.open) dialog.showModal();
}

async function post(action, body, token = state.token) {
  const r = await fetch("./api/" + action, {
    method: "POST", headers: { "Content-Type": "application/json", "X-Home-AI": token },
    body: JSON.stringify(body), cache: "no-store",
  });
  const result = await r.json();
  if (!r.ok) throw new Error(r.status === 502 ? "Het model kon niet antwoorden. Geen ander model geprobeerd."
    : errors[result.error] || "De actie is mislukt. Controleer de instellingen.");
  return result;
}

async function save(action, body, success, token = state.token) {
  const message = dialog.open ? byId("problem") : byId("feedback");
  message.textContent = "Bezig…";
  try {
    const result = await post(action, body, token);
    dialog.close();
    if (result.secret) showSecret(result.secret, action === "secret" && state.projects.find(p => p.id === body.id)?.legacy);
    await refresh();
    byId("feedback").textContent = success;
  } catch (err) {
    message.textContent = err.message;
  }
}

function showSecret(secret, legacy) {
  const value = input(secret);
  value.className = "secret";
  value.readOnly = true;
  showDialog("Projectsecret", el("p", "", legacy
    ? "Nog niet actief. Stel dit secret zelf in bij beide add-ons en herstart beide."
    : "Kopieer dit secret nu naar de toepassing. Je ziet het maar één keer."), value,
    button("Kopiëren", async () => {
      value.select();
      try {
        await navigator.clipboard.writeText(value.value);
        byId("problem").textContent = "Gekopieerd.";
      } catch {
        byId("problem").textContent = "Kopieer de geselecteerde tekst handmatig.";
      }
    }));
}

function rotate(p) {
  const token = state.token;
  showDialog("Secret voor " + titleOf(p), el("p", "", p.legacy
    ? "Genereer een voorstel. Het huidige secret in Home Assistant verandert niet."
    : "Het vorige secret vervalt direct. Pas daarna de toepassing aan."),
    button("Nieuw secret genereren", () => save("secret", { id: p.id }, "", token), ""));
}

function pending(p) {
  const next = route(p, p.v1);
  return p.legacy && (p.active.provider !== next.provider || p.active.model !== next.model);
}

function projectCard(p) {
  const card = block("box", block("row",
    block("tools", el("span", "mark", titleOf(p).slice(0, 2).toUpperCase()),
      block("", el("h2", "", titleOf(p)), el("small", "", p.id + " · " + p.daily_limit + " per dag" + (p.legacy ? " · HA + v1" : " · v2")))),
    block("tools", button("Chat", () => openChat(p), "soft"), button("Secret", () => rotate(p)),
      button("Bewerken", () => editProject(p)))));
  for (const f of routes(p)) {
    const label = p.root ? "Projectmodel" : titleOf(f);
    const row = block("row assignment", block("", el("strong", "", label), el("small", "", target(f)),
      el("small", "", (f.kind === "chat" ? "Chat" : "Keuze") + (f.allowed ? " · v2 toegestaan" : " · v2 uit")
        + (f.id && p.default === f.id ? " · Zonder functienaam" : "") + (p.legacy && f.id === (p.v1 || "") ? " · v1" : ""))));
    const tools = block("tools");
    if (f.id) tools.append(button("Chat", () => openChat(p, f.id), "soft"));
    tools.append(button("Model wijzigen", () => editProject(p, false, f.id)));
    row.append(tools);
    card.append(row);
  }
  if (pending(p)) card.append(el("p", "notice", "v1 gebruikt nog " + target(p.active) + ". Herstart buiten een synchronisatie om de wijziging toe te passen."));
  card.append(block("tools", button("+ Functie toevoegen", () => editProject(p, true))));
  return card;
}

function projectsPage() {
  heading("Projecten", "Kies per project of functie welk AI-model je gebruikt.",
    button("+ Nieuw project", () => editProject(), ""));
  const cards = block("stack", ...state.projects.map(projectCard));
  if (!state.projects.length) cards.append(block("box", el("h2", "", "Nog geen projecten"),
    el("p", "muted", "Installeer een lokaal model of stel een cloudsleutel in. Maak daarna een project voor je toepassing.")));
  const local = readyModels();
  const keys = Object.keys(state.providers).filter(k => state.providers[k]);
  const side = block("stack", block("box", el("h2", "", "Beschikbare modellen"),
    el("p", "hint", local.length + " lokaal geïnstalleerd"), ...local.map(m => el("small", "", m.id)),
    block("tools", button("Lokale modellen", () => navigate("local"))),
    el("p", "assignment hint", keys.map(k => providers[k]).join(", ") || "Geen cloudsleutels ingesteld"),
    block("tools", button("Cloudmodellen", () => navigate("cloud")))),
    block("box", el("h2", "", "Eén secret per project"),
      el("p", "hint", "Alle functies en tests delen de daglimiet. Toepassingen krijgen alleen toegang tot de taken die je toestaat.")));
  panel.append(block("grid", cards, side));
}

function uses(provider, model) {
  const matches = [];
  for (const p of state.projects) {
    const assignments = [...routes(p)];
    if (pending(p)) assignments.push(p.active);
    for (const f of assignments) {
      if (f.provider !== provider || (model && f.model !== model)) continue;
      matches.push(titleOf(p) + (f === p.active ? " · v1 tot herstart" : f.id ? " › " + titleOf(f) : "") + " · " + f.model);
    }
  }
  return matches;
}

function modelCard(title, status, dep, ...tools) {
  return block("box", block("row", block("", el("h2", "", title), el("small", "", status)), block("tools", ...tools)),
    block("assignment", el("strong", "", dep.length ? "In gebruik door" : "Niet in gebruik"), ...dep.map(s => el("small", "", s))));
}

const mb = bytes => oneDecimal.format(bytes / 1000000) + " MB";
const hardware = () => state.engine.arch.toUpperCase() + " · " + nf.format(state.engine.cpus) + " logische CPU’s";
const engineName = e => "llama.cpp " + e.version + " · build " + e.build;

async function installation(model) {
  const token = state.token;
  const cancel = button("Annuleren", () => dialog.close());
  const loading = el("p", "hint", "Installatiegegevens controleren…");
  showDialog("Lokale AI", loading, cancel);
  try {
    const plan = await post("plan", { id: model?.id || "" }, token);
    if (!loading.isConnected || !dialog.open) return;
    const summary = block("stack", el("small", "", "Gedetecteerd op deze machine: " + hardware()),
      tile("Engine voor Linux · " + plan.arch.toUpperCase(), engineName(plan),
        plan.engineSize ? mb(plan.engineSize) + " van GitHub" : "Al geïnstalleerd · wordt hergebruikt"));
    if (model) summary.append(tile("Model", model.id, plan.total === plan.engineSize
      ? "GGUF al aanwezig · geen nieuwe download" : mb(plan.total - plan.engineSize) + " van Hugging Face"));
    else summary.append(el("small", "", "Voor de wissel test Home AI de geïnstalleerde modellen lokaal met een kort testbericht. Je eigen vragen worden niet gebruikt."));
    summary.append(block("row assignment", el("strong", "", "Totale download"), el("strong", "", mb(plan.total))),
      el("small", "", "Home AI controleert de bestanden vóór gebruik. Na de installatie werkt lokale AI zonder internet."));
    const start = button("Downloaden en installeren", async () => {
      start.disabled = cancel.disabled = true;
      await save("install", { id: plan.id, confirm: plan.confirm }, "Installatie gestart. De status wordt automatisch vernieuwd.", token);
      start.disabled = cancel.disabled = false;
    }, "");
    showDialog(model ? "Installatie bevestigen" : "Engine bijwerken", summary, block("tools assignment", cancel, start));
  } catch (err) {
    if (dialog.open && loading.isConnected) showDialog("Lokale AI", el("p", "", err.message), cancel);
  }
}

function engineNotice() {
  const e = state.engine;
  if (!e.configured) return el("p", "notice", "Deze Home AI-build heeft geen vertrouwde engine voor dit platform. Cloudmodellen blijven beschikbaar.");
  if (e.busy) return el("p", "hint", "Bezig met downloaden en controleren…");
  if (e.error) return el("p", "notice", (errors[e.error] || "Download, controle of start van de engine mislukt.")
    + (e.build ? " De vorige versie blijft beschikbaar." : " Probeer de installatie opnieuw."));
  return el("p", "hint", e.build ? "Alle lokale modellen delen deze engine." : "Bij het eerste model installeer je ook de passende engine.");
}

function settingsPage() {
  const e = state.engine, dep = uses("local");
  const saved = state.local.filter(m => m.status === "installed");
  const size = saved.reduce((n, m) => n + m.size, 0);
  heading("Instellingen", "Beheer de gedeelde engine op deze Home Assistant-machine.");
  const tools = block("tools");
  if (e.build) {
    const update = button("Bijwerken", () => installation());
    const remove = button("Verwijderen", () => {
      const token = state.token;
      showDialog("Engine verwijderen", el("p", "", "Je modelbestanden blijven bewaard. Je kunt ze pas weer gebruiken nadat je de engine opnieuw hebt geïnstalleerd."),
        block("tools", button("Annuleren", () => dialog.close()),
          button("Engine verwijderen", () => save("remove_engine", {}, "Engine verwijderd.", token), "danger")));
    }, "danger");
    update.disabled = e.busy;
    remove.disabled = e.busy || dep.length > 0;
    tools.append(update, remove);
  }
  tools.append(button("Lokale modellen", () => navigate("local"), "soft"));
  panel.append(block("box", block("row", block("", el("h2", "", "Lokale AI"), el("small", "", hardware())), tools),
    block("stats assignment", tile("Engine", e.build ? engineName(e) : "Niet geïnstalleerd", mb(e.size)),
      tile("Modellen", mb(size), saved.length === 1 ? "1 geverifieerd GGUF-bestand" : saved.length + " geverifieerde GGUF-bestanden"),
      tile("Opslag in gebruik", mb(e.size + size), "Engine en modellen")),
    engineNotice(), ...dep.map(v => el("small", "", v)),
    el("p", "hint", "Een lopend antwoord wordt nooit onderbroken. Verwijderen kan pas als er geen lokale toewijzingen meer zijn.")));
}

function localPage() {
  const e = state.engine;
  heading("Lokale modellen", "Alleen installatie en updates hebben internet nodig.", button("Instellingen", () => navigate("settings")));
  const labels = { installed: "Geïnstalleerd", absent: "Niet geïnstalleerd", installing: "Downloaden en controleren…",
    verifying: "Controleren…", no_space: "Onvoldoende opslagruimte", failed: "Download of controle mislukt" };
  const list = block("stack", block("box", el("h2", "", e.build ? engineName(e) : "Lokale AI"),
    el("small", "", hardware()), engineNotice()));
  for (const m of state.local) {
    const dep = uses("local", m.id);
    const installed = m.status === "installed";
    const tools = [];
    if (!installed || !e.build) {
      const install = button(installed ? "Engine installeren" : "Installeren", () => installation(m), "");
      install.disabled = !e.configured || e.busy || ["verifying", "installing"].includes(m.status);
      tools.push(install);
    }
    if (installed) {
      const remove = button("Verwijderen", () => save("remove", { id: m.id }, "Model verwijderd."), "danger");
      remove.disabled = e.busy || dep.length > 0;
      tools.push(remove);
    }
    const label = installed && !e.build ? "Model aanwezig · engine ontbreekt" : labels[m.status];
    list.append(modelCard(m.id, label + " · " + mb(m.size) + " · GGUF", dep, ...tools));
  }
  panel.append(list, el("p", "hint", "llama.cpp laadt één model tegelijk op de CPU. Bij uitval gaan je gegevens nooit automatisch naar de cloud."));
}

function keyDialog(provider) {
  const token = state.token;
  const key = input("", "password");
  key.autocomplete = "new-password";
  key.required = true;
  const form = el("form");
  form.append(field("API-sleutel", key), el("small", "", "Home AI controleert de sleutel bij de aanbieder en bewaart hem alleen op de server."),
    el("button", "", "Controleren en opslaan"));
  form.addEventListener("submit", ev => {
    ev.preventDefault();
    const value = key.value.trim();
    key.value = "";
    save("provider", { provider, key: value, action: "save" }, "Sleutel gecontroleerd en opgeslagen.", token);
  });
  showDialog(providers[provider], form);
}

function cloudPage() {
  heading("Cloudmodellen", "Stel één API-sleutel per aanbieder in voor alle bijbehorende modellen.");
  const list = block("stack");
  for (const [provider, enabled] of Object.entries(state.providers)) {
    const dep = uses(provider);
    const tools = [button(enabled ? "Vervangen" : "Sleutel instellen", () => keyDialog(provider), "")];
    if (enabled) {
      tools.push(button("Controleren", () => save("provider", { provider, action: "check" }, "De aanbieder accepteert de sleutel.")));
      const remove = button("Verwijderen", () => save("provider", { provider, action: "remove" }, "Sleutel uitgeschakeld."), "danger");
      remove.disabled = dep.length > 0;
      tools.push(remove);
    }
    list.append(modelCard(providers[provider], enabled ? "Sleutel ingesteld" : "Geen sleutel", dep, ...tools));
  }
  if (state.custom) list.append(modelCard("Eigen server", "Beheerd in de Home Assistant-opties", uses("custom")));
  panel.append(list);
}

function input(value, type = "text") {
  const n = el("input");
  n.type = type;
  n.value = value || "";
  return n;
}

function check(value) {
  const n = input("", "checkbox");
  n.checked = Boolean(value);
  return n;
}

function field(label, control) {
  const n = el("label");
  if (control.type === "checkbox") n.append(control, " " + label);
  else n.append(label, control);
  return n;
}

function select(items, value) {
  const n = el("select");
  for (const [key, label] of items) {
    const o = el("option", "", label);
    o.value = key;
    n.append(o);
  }
  n.value = value || "";
  return n;
}

function identifier(value) {
  const n = input(value);
  n.pattern = "[A-Za-z0-9_.\\-]{1,40}";
  n.required = true;
  n.readOnly = Boolean(value);
  n.placeholder = "Letters, cijfers, punt, _ of -";
  return n;
}

function assignment(f, split, legacy, remove, changed) {
  const box = el("fieldset");
  const id = identifier(f.id), name = input(f.name);
  if (split) {
    id.addEventListener("input", changed);
    box.append(el("legend", "", "Functie"), block("formgrid", field("Vaste functie-ID", id), field("Weergavenaam", name)));
  } else box.append(el("legend", "", "Projectmodel"));
  const kind = select([["choose", "Keuze uit opties"], ["chat", "Chat"]], f.kind || (legacy ? "choose" : "chat"));
  kind.disabled = legacy && !split;
  const allowed = check(f.allowed);
  kind.addEventListener("change", () => {
    allowed.checked = false;
    changed();
  });
  const installed = readyModels();
  const available = Object.keys(providers).filter(k => state.providers[k] || (k === "local" && installed.length) || (k === "custom" && state.custom));
  if (f.provider && !available.includes(f.provider)) available.push(f.provider);
  const provider = select([["", "Kies een aanbieder"], ...available.map(k => [k, k === "custom" || k === "local" ? providers[k] : "Cloud · " + providers[k]])], f.provider);
  provider.required = true;
  const holder = block("");
  let model;
  function models() {
    const chosen = provider.value;
    const original = chosen === f.provider ? f.model : "";
    if (chosen === "local") {
      const choices = installed.map(m => [m.id, m.id]);
      if (original && !choices.some(([id]) => id === original)) choices.push([original, original + " · niet beschikbaar"]);
      model = select([["", "Kies een model"], ...choices], original);
    } else {
      model = input(original || (chosen === "custom" ? state.custom.model : ""));
      model.placeholder = "Exacte model-ID van de aanbieder";
    }
    model.required = true;
    holder.replaceChildren(field("Model", model));
  }
  provider.addEventListener("change", models);
  models();
  box.append(block("formgrid", field("Aanbieder", provider), holder), field("Taak", kind),
    field("Deze taak toestaan voor de toepassing (v2)", allowed));
  if (split) box.append(button("Functie verwijderen", remove, "danger"));
  return { box, id, kind, read: () => ({ id: split ? id.value : "", name: name.value.trim(), kind: kind.value,
    provider: provider.value, model: model.value.trim(), allowed: allowed.checked }) };
}

function editProject(p, add = false, focusID) {
  const token = state.token;
  const form = el("form"), id = identifier(p?.id), name = input(p?.name);
  const limit = input(p?.daily_limit || 300, "number"), show = check(p?.show_requests);
  limit.min = "1";
  limit.max = "5000";
  limit.required = true;
  const profile = select([["", "Geen (alleen chat)"], ...state.profiles.map(v => [v, v])], p?.profile);
  profile.disabled = show.disabled = limit.disabled = Boolean(p?.legacy);
  form.append(block("formgrid", field("Vaste project-ID", id), field("Weergavenaam", name)),
    block("formgrid", field("Daglimiet", limit), field("Keuzeprofiel", profile)), field("Tekst tonen bij aanvragen", show));
  if (p?.legacy) form.append(el("p", "notice", "Profiel, log en limiet staan in Home Assistant. Een ander v1-model wordt pas actief na herstart. Herstart buiten een synchronisatie: de app kan eerdere keuzes opnieuw verwerken."));
  const fields = block("stack"), defaults = block("formgrid");
  let split = Boolean(p?.features), rows = [], unnamed, v1;
  function rebuildDefaults() {
    defaults.replaceChildren();
    if (!split) return;
    const options = rows.filter(row => row.id.value).map(row => [row.id.value, row.id.value]);
    unnamed = select([["", "Kies een functie"], ...options], unnamed?.value ?? p?.default);
    unnamed.required = true;
    defaults.append(field("Zonder functienaam (v2)", unnamed));
    if (p?.legacy) {
      const choices = options.filter(([v]) => rows.some(r => r.id.value === v && r.kind.value === "choose"));
      v1 = select([["", "Kies een keuzetaak"], ...choices], v1?.value ?? p.v1);
      v1.required = true;
      defaults.append(field("Vaste keuzetaak (v1)", v1));
    }
  }
  function append(f) {
    const row = assignment(f, split, p?.legacy, () => {
      rows = rows.filter(r => r !== row);
      row.box.remove();
      if (!rows.length) {
        split = false;
        append({});
      }
      rebuildDefaults();
    }, rebuildDefaults);
    rows.push(row);
    fields.append(row.box);
    return row;
  }
  function addFeature() {
    if (!split) {
      const original = rows[0].read();
      fields.replaceChildren();
      rows = [];
      split = true;
      append(original);
    } else append({});
    rebuildDefaults();
    rows.at(-1).id.focus();
  }
  for (const f of p ? routes(p) : [{}]) append(f);
  rebuildDefaults();
  form.append(fields, button("+ Functie toevoegen", addFeature), defaults,
    el("small", "", "Elke functie heeft een eigen model. Verwijder alle functies om terug te gaan naar één projectmodel."),
    el("button", "", p ? "Opslaan" : "Project maken"));
  form.addEventListener("submit", ev => {
    ev.preventDefault();
    const assignments = rows.map(r => r.read());
    if (!profile.value && assignments.some(f => f.kind === "choose")) {
      byId("problem").textContent = "Selecteer het ingebouwde keuzeprofiel voor deze toepassing.";
      return;
    }
    const routing = split ? { features: assignments, default: unnamed.value, v1: v1?.value || "" } : { root: assignments[0] };
    save(p ? "update" : "create", { id: id.value, name: name.value.trim(), daily_limit: Number(limit.value),
      profile: profile.value, show_requests: show.checked, ...routing }, "Project opgeslagen.", token);
  });
  showDialog(p ? "Project bewerken" : "Nieuw project", form);
  if (add) addFeature();
  else if (focusID !== undefined) rows.find(row => row.id.value === focusID)?.box.scrollIntoView();
}

function bubble(label, text, mine) {
  const b = block(mine ? "bubble mine" : "bubble", el("small", "", label));
  b.append(text);
  return b;
}

// No browser storage. A pending request retains its original transcript even
// when the user closes the chat, edits the model or opens another feature.
const transcripts = new Map();
const busy = new Set();
function testChat(p, id, f) {
  const key = JSON.stringify([p.id, id]);
  const threads = transcripts.get(key) || [];
  const fingerprint = JSON.stringify([f.id, f.provider, f.model]);
  // A restart or key change can point the same model ID at another account or server.
  const token = state.token;
  if (threads.at(-1)?.fingerprint !== fingerprint || threads.at(-1).token !== token) {
    threads.push({ fingerprint, token, label: target(f), turns: [] });
  }
  transcripts.set(key, threads);
  const thread = threads.at(-1);
  const testing = byId("testing");
  const form = el("form"), message = el("textarea"), send = el("button", "", "Versturen");
  message.required = true;
  message.maxLength = 4096;
  const list = block(""), error = el("p", "notice");
  function redraw() {
    list.replaceChildren();
    for (const item of threads) {
      if (!item.turns.length) continue;
      list.append(el("strong", "", item.label + (item === thread ? "" : " · alleen lezen")));
      for (const turn of item.turns) list.append(bubble("Jij", turn.message, true), bubble("Model", turn.reply));
    }
    send.disabled = !f.provider || busy.has(thread);
    send.textContent = busy.has(thread) ? "Wachten op antwoord…" : "Versturen";
  }
  form.append(field("Testbericht", message), send, error);
  form.addEventListener("submit", async ev => {
    ev.preventDefault();
    if (busy.has(thread)) return;
    const text = message.value.trim();
    if (!text || new TextEncoder().encode(text).length > 4096) {
      error.textContent = "Vul een bericht van maximaal 4096 bytes in.";
      return;
    }
    busy.add(thread);
    message.disabled = true;
    error.textContent = "";
    redraw();
    try {
      const result = await post("test", { id: p.id, feature: id || undefined, message: text, history: thread.turns.slice(-3) }, token);
      if (JSON.stringify([result.feature, result.provider, result.model]) !== fingerprint) throw new Error(errors.refresh);
      thread.turns.push({ message: text, reply: result.reply });
      message.value = "";
    } catch (err) {
      error.textContent = err.message;
    } finally {
      message.disabled = false;
      busy.delete(thread);
      redraw();
      if (activeThread === thread && !form.isConnected) openChat(p, id, true);
    }
  });
  activeThread = thread;
  testing.replaceChildren(block("box", el("strong", "", target(f)),
    el("p", "hint", "Alleen in dit tabblad. Je test het model als beheerder, niet het keuzeprofiel. De laatste drie testantwoorden en vragen gaan mee. Elke test telt voor de daglimiet."),
    list, form));
  redraw();
}

let activeThread;
function openChat(p, id = "", test = false) {
  page = test ? "test" : "requests";
  scope = id;
  current = p.id;
  const f = route(p, id);
  clearPanel();
  heading(titleOf(p) + (id ? " › " + titleOf(f) : ""),
    (!id && p.features ? "Zonder functienaam via " + titleOf(f) + " · " : "") + target(f),
    button("Terug naar projecten", () => navigate("projects")));
  panel.append(block("tools", button("Aanvragen", () => openChat(p, id), test ? "outline" : ""),
    button("Testchat", () => openChat(p, id, true), test ? "" : "outline")));
  byId("requests").hidden = test;
  byId("testing").hidden = !test;
  byId("figures").hidden = true;
  if (test) testChat(p, id, f);
  load();
}

function clearPanel() {
  activeThread = undefined;
  panel.replaceChildren();
  byId("requests").hidden = byId("testing").hidden = true;
  byId("testing").replaceChildren();
  byId("list").replaceChildren();
  byId("figures").hidden = page !== "projects";
  for (const tab of tabs) byId(tab).className = (tabs.includes(page) ? page : "projects") === tab ? "selected" : "";
}

function navigate(tab) {
  page = tab;
  scope = "";
  byId("feedback").textContent = "";
  clearPanel();
  if (!state) return;
  if (tab === "local") localPage();
  else if (tab === "settings") settingsPage();
  else if (tab === "cloud") cloudPage();
  else projectsPage();
}

async function refresh() {
  const seq = ++revision;
  try {
    const r = await fetch("./api/state", { cache: "no-store" });
    if (!r.ok) throw new Error("status " + r.status);
    const data = await r.json();
    if (seq !== revision) return;
    state = data;
    const p = state.projects.find(item => item.id === current);
    if (!tabs.includes(page) && p && route(p, scope)) openChat(p, scope, page === "test");
    else navigate(tabs.includes(page) ? page : "projects");
    await load();
  } catch (err) {
    byId("feedback").textContent = "Instellingen laden mislukt: " + err.message;
  }
}

for (const tab of tabs) byId(tab).addEventListener("click", () => navigate(tab));
byId("close").addEventListener("click", () => dialog.close());
dialog.addEventListener("close", () => { if (!dialog.open) editor.replaceChildren(); });
byId("refresh").addEventListener("click", refresh);
byId("client").addEventListener("change", ev => { current = ev.target.value; load(); });
function poll() {
  if (document.hidden) return;
  if (!state || ((page === "local" || page === "settings") && !dialog.open)) refresh();
  else load();
}
setInterval(poll, 10000);
document.addEventListener("visibilitychange", poll);
refresh();
