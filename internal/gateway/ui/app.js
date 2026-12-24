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
  none: { label: "Niets gekozen", tone: "none", answer: "Het model koos geen optie." },
  rejected: { label: "Onbruikbaar antwoord", tone: "warn",
    answer: "Het antwoord was geen optie van de lijst en is genegeerd." },
  daily_limit: { label: "Dagelijkse limiet", tone: "warn", answer: "Niet gevraagd: de dagelijkse limiet is bereikt." },
  provider_error: { label: "Fout bij aanbieder", tone: "bad", answer: "De aanbieder gaf geen bruikbaar antwoord." },
  timeout: { label: "Te traag", tone: "bad", answer: "De aanbieder antwoordde niet op tijd." },
  mcp_error: { label: "Fout bij toepassing", tone: "bad", answer: "Home AI kon geen gegevens opvragen bij de toepassing. Controleer het MCP-adres en het log van de toepassing." },
};
// A refused request is counted, never listed. A failed sign-in (401) is no client's:
// the page shows it once, for the whole gateway, in the footer.
const COUNTED = {
  bad_request: { label: "Foute vraag van de toepassing", tone: "warn" },
};
// What went wrong with an MCP call, by the code the add-on records. Without a code the model got a result.
const LOOKUP_PROBLEMS = {
  refused: "geweigerd door de toepassing",
  error: "fout gemeld door de toepassing",
  empty: "geen resultaat",
  too_large: "resultaat te groot",
  failed: "mislukt",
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
    tile("Tokens (stukjes tekst)", nf.format(s.tokensIn) + " in / " + nf.format(s.tokensOut) + " uit",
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

const section = (title, ...children) => block("", el("div", "k", title), ...children);

// The prompts the reader closed, by the time of their question: a new question draws the list again.
const closedPrompts = new Set();
function renderPrompt(e) {
  const d = el("details", "prompt");
  d.open = !closedPrompts.has(e.at);
  d.addEventListener("toggle", () => { if (d.open) closedPrompts.delete(e.at); else closedPrompts.add(e.at); });
  d.append(el("summary", null, "Systeemprompt"), el("div", "text muted", e.instructions));
  return d;
}

const size = (n) => n < 1000 ? nf.format(n) + " bytes" : oneDecimal.format(n / 1000) + " kB";

function describeArguments(text) {
  try {
    const pairs = Object.entries(JSON.parse(text));
    if (!pairs.length) return "geen argumenten";
    return pairs.map(([k, v]) => k + ": " + (typeof v === "string" ? v : JSON.stringify(v))).join(", ");
  } catch {
    return text; // cut off, so no JSON any more
  }
}

// renderLookups lists what the model looked up in the application, in order.
function renderLookups(e) {
  const calls = e.lookups || [];
  const box = section("MCP-aanroepen (" + nf.format(calls.length) + ")");
  box.className = "lookups";
  if (!calls.length) box.append(el("div", "muted small", "Het model zocht niets op."));
  const list = el("ol");
  for (const c of calls) {
    const line = block("lookup", el("code", null, c.tool));
    if (c.problem) line.append(el("span", "problem", LOOKUP_PROBLEMS[c.problem] || c.problem));
    line.append(el("span", "muted", ms(c.millis) + (c.bytes ? " · " + size(c.bytes) : "")));
    const item = el("li");
    item.append(line);
    if (c.arguments) item.append(el("div", "text muted", describeArguments(c.arguments)));
    list.append(item);
  }
  if (calls.length) box.append(list);
  return box;
}

function renderCard(e, showText, order) {
  let o = OUTCOMES[e.outcome] || { label: String(e.outcome), tone: "none" };
  const refused = e.outcome === "daily_limit" && !e.modelCalls;
  if (e.outcome === "daily_limit" && !refused) o = { ...o, answer: "De dagelijkse limiet werd bereikt tijdens deze vraag." };
  const card = el("article", "card");
  const head = el("header");
  head.append(el("span", null, when(e.at)), el("strong", null, e.feature || "Project"), el("span", "badge " + o.tone, o.label));
  card.append(head);
  if (showText) {
    const qa = el("div", "qa");
    if (e.question) {
      const asked = section("Vraag", el("div", e.instructions ? "text big" : "text", e.question));
      if (e.instructions) asked.append(renderPrompt(e));
      const answered = section("Antwoord", el("div", "text", e.reply || o.answer));
      if (e.modelCalls) answered.append(renderLookups(e));
      qa.append(asked, answered);
    } else {
      qa.append(renderQuestion(e, order), renderAnswer(e, o));
    }
    card.append(qa);
  } else {
    card.append(el("p", "off", "Tekst staat uit. Zet het tonen aan bij ‘Bewerken’, of met show_requests voor een project uit Home Assistant."));
    if (e.modelCalls) card.append(renderLookups(e));
  }

  const hasTokens = e.tokensIn != null || e.tokensOut != null;
  const tokens = hasTokens
    ? (e.tokensIn != null ? nf.format(e.tokensIn) : DASH) + " in / " + (e.tokensOut != null ? nf.format(e.tokensOut) : DASH) + " uit"
    : DASH;
  const foot = el("footer", "foot");
  foot.append(
    el("span", null, "model " + (e.model || DASH)),
    el("span", null, "tokens " + tokens),
    el("span", null, "duur " + (refused ? DASH : ms(e.millis || 0))),
  );
  if (e.modelCalls) foot.append(el("span", null, nf.format(e.modelCalls) + " keer geteld voor de daglimiet"));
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

let drawn = ""; // what the list shows now
function render(data) {
  const names = data.clients || [];
  renderPicker(names, data.client || "");
  document.getElementById("address").textContent = data.address || "onbekend";
  // The sentence in the page says what to do with a hostname; without one it points to the documentation.
  if (!data.address) document.getElementById("addrhint").textContent = "Zie de documentatie, stap 6, voor de hostnaam.";
  document.getElementById("authfailed").textContent =
    "Mislukte aanmeldingen: " + nf.format(Number(data.authFailed) || 0) + " (alle toepassingen samen, sinds de start)"
    + (data.authFailed ? ". Controleer het secret in je toepassing." : "");
  document.getElementById("stats").replaceChildren(...(names.length ? renderStats(data.stats) : []));
  const entries = (data.entries || []).filter(e => !scope || e.feature === scope);
  const order = data.fieldOrder || [];
  // Drawn only when something changed, or every refresh would drop the reader's text selection and focus.
  const list = document.getElementById("list");
  const content = JSON.stringify([entries, data.showText, order]);
  if (list.firstChild && drawn === content) return;
  drawn = content;
  list.replaceChildren(
    ...(entries.length
      ? entries.map((e) => renderCard(e, data.showText, order))
      : [el("p", "muted", "Je toepassing heeft nog niets gevraagd sinds Home AI startte. Testchats staan hier niet bij.")]),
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
  refresh: "Er is intussen iets gewijzigd of Home AI is herstart. Sluit dit venster of vernieuw de pagina en probeer opnieuw.",
  not_saved: "Niet opgeslagen. Kijk na of elke naam en ID maar één keer voorkomt en of je overal een model koos. Klopt dat? Controleer dan de vrije opslagruimte.",
  mcp_address: "Dit MCP-adres kan niet. Neem het volledig over uit het log van je toepassing, van http tot en met /mcp. Het moet in je eigen netwerk staan.",
  provider: "De aanbieder accepteert deze sleutel niet of is niet bereikbaar. Controleer de sleutel en je internetverbinding.",
  daily_limit: "De daglimiet van dit project is bereikt. Morgen kan het weer, of verhoog de limiet bij ‘Bewerken’.",
  off: "Dit project heeft nog geen model. Kies er een bij ‘Model wijzigen’.",
  bad_request: "Ongeldige invoer of te lang bericht.",
  engine: "De engine (het programma dat lokale modellen uitvoert) kon niet worden opgehaald. Controleer de internetverbinding en probeer later opnieuw.",
  current: "De nieuwste engine is al geïnstalleerd.",
  plan: "Deze bevestiging is verlopen. Sluit dit venster en klik opnieuw op Installeren of Bijwerken.",
  busy: "Lokale AI is in gebruik. Probeer opnieuw zodra de lopende taak klaar is.",
  assigned: "Dit wordt nog gebruikt. Kies eerst een ander model bij elk project onder ‘In gebruik door’. Wacht er een wijziging op een herstart, herstart dan ook Home AI.",
  no_space: "Onvoldoende opslagruimte. Maak ruimte vrij en probeer opnieuw.",
};
const readyModels = () => state.engine.build ? state.local.filter(m => m.status === "installed") : [];
const routes = p => p.root ? [p.root] : p.features;
const route = (p, id) => routes(p).find(f => f.id === (id || p.default || ""));
const titleOf = item => item.name || item.id;
const target = f => {
  if (!f?.provider) return "Geen model";
  const kind = f.provider === "local" ? "Lokaal" : f.provider === "custom"
    ? (state.custom.external ? "Eigen server via internet" : "Eigen server in je netwerk") : "Cloud · " + providers[f.provider];
  return kind + " · " + f.model;
};

function block(cls, ...children) {
  const n = el("div", cls);
  n.append(...children);
  return n;
}

// Icons are templates in index.html; the script only copies them.
const icon = name => byId("icon-" + name).content.firstElementChild.cloneNode(true);

// marked is an element with an icon in front of its text.
function marked(n, mark) {
  n.prepend(mark);
  return n;
}

// badge shows at a glance whether a question stays at home or leaves it.
function badge(f) {
  const away = f.provider === "openai" || f.provider === "gemini" || f.provider === "custom" && state.custom.external;
  return marked(el("span", "tag" + (away ? " cloud" : ""), away ? "Cloud" : f.provider === "local" ? "Lokaal" : "Eigen server"),
    icon(away ? "cloud" : "local"));
}

function button(text, action, cls = "outline", mark) {
  const b = el("button", cls, text);
  if (mark) b.prepend(mark);
  b.type = "button";
  b.addEventListener("click", action);
  return b;
}

// info is an explanation box: what something is, or with tone "warn" what to do about it.
function info(tone, title, ...lines) {
  return block("info" + (tone ? " " + tone : ""), icon(tone ? "info" : "shield"),
    block("", el("strong", "", title), ...lines.map(line => typeof line === "string" ? el("p", "", line) : line)));
}

// steps is a numbered list for an explanation box.
function steps(...lines) {
  const list = el("ol");
  list.append(...lines.map(line => el("li", "", line)));
  return list;
}

const availableProviders = () => Object.keys(providers).filter(k =>
  state.providers[k] || k === "local" && readyModels().length || k === "custom" && state.custom);

const privacy = () => info("", "Lokaal blijft lokaal",
  "Is een lokaal model niet beschikbaar, dan gaat je vraag nooit automatisch naar de cloud.");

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
  if (!r.ok) throw new Error(r.status === 502 ? "Het model gaf geen antwoord. Controleer de naam van het model, je sleutel en je tegoed bij de aanbieder. Home AI probeert nooit vanzelf een ander model."
    : errors[result.error] || "De actie is mislukt. Controleer de instellingen.");
  return result;
}

async function save(action, body, success, token = state.token) {
  const message = dialog.open ? byId("problem") : byId("feedback");
  message.textContent = "Bezig…";
  try {
    const result = await post(action, body, token);
    dialog.close();
    const warning = result.unknown
      ? "Let op: de aanbieder heeft geen model met de naam " + result.unknown + ". Waarschijnlijk een tikfout: verbeter de naam bij ‘Model wijzigen’." : "";
    if (result.secret) {
      showSecret(result.secret, action === "secret" && state.projects.find(p => p.id === body.id)?.legacy);
      byId("problem").textContent = warning;
    }
    await refresh();
    byId("feedback").textContent = warning ? success + " " + warning : success;
    byId("feedback").className = warning ? "notice" : "";
  } catch (err) {
    message.textContent = err.message;
  }
}

function showSecret(secret, legacy) {
  const value = input(secret);
  value.className = "secret";
  value.readOnly = true;
  showDialog("Secret voor je toepassing", el("p", "", legacy
    ? "Dit secret is nog niet actief."
    : "Je ziet het maar één keer. Kwijt? Maak dan een nieuw via ‘Secret’."), value,
    button("Kopiëren", async () => {
      value.select();
      try {
        await navigator.clipboard.writeText(value.value);
        byId("problem").textContent = "Gekopieerd.";
      } catch {
        byId("problem").textContent = "Kopieer de geselecteerde tekst handmatig.";
      }
    }, "outline", icon("copy")), info("", legacy ? "Zo maak je het actief" : "Zo koppel je je toepassing", legacy
      ? steps("Zet in Home Assistant dit secret in de configuratie van Home AI, bij deze client (clients → secret).",
        "Zet hetzelfde secret in de instellingen van je toepassing.", "Herstart beide add-ons.")
      : steps("Kopieer het secret.", "Plak het in de instellingen van je toepassing.",
        "Vul daar als host van Home AI in: " + byId("address").textContent + " (poort 8099).")));
}

// Nothing is thrown away on a single click.
function confirmDelete(title, text, label, action, body, success) {
  const token = state.token;
  showDialog(title, el("p", "", text), block("tools", button("Annuleren", () => dialog.close()),
    button(label, () => save(action, body, success, token), "danger")));
}

function rotate(p) {
  const token = state.token;
  showDialog("Secret voor " + titleOf(p), el("p", "", "Het secret is het wachtwoord waarmee je toepassing zich bij Home AI aanmeldt."),
    info("warn", p.legacy ? "Je huidige secret blijft werken" : "Het oude secret stopt meteen met werken", p.legacy
      ? "Home AI maakt een nieuw secret, maar zet het nog niet actief. Dat doe je zelf in Home Assistant."
      : "Je toepassing krijgt geen antwoord tot je daar het nieuwe secret invult."),
    button("Nieuw secret genereren", () => save("secret", { id: p.id }, "", token), "", icon("key")));
}

function pending(p) {
  const next = route(p, p.v1);
  return p.legacy && (p.active.provider !== next.provider || p.active.model !== next.model);
}

// restartBox says what the pinned v1 model means and what to do about it.
function restartBox(p) {
  const name = titleOf(p), old = p.active.provider ? target(p.active) : "";
  return info("warn", "Het nieuwe model wacht op een herstart",
    (old ? name + " gebruikt nog " + old + "." : name + " krijgt nog geen antwoord.")
      + " Na een herstart van Home AI wordt dat " + target(route(p, p.v1)) + ". De testchat gebruikt het nieuwe model al.",
    steps("Wacht tot " + name + " klaar is met synchroniseren, plus een paar minuten.",
      "Ga in Home Assistant naar Instellingen → Add-ons (of Apps) → Home AI.", "Klik op Herstarten."),
    "Daarna kan " + name + " openstaande items opnieuw laten beoordelen; dat telt mee voor de daglimiet. De lijst met aanvragen en de statistieken beginnen opnieuw.",
    "Doe je niets, dan blijft het oude model werken tot de volgende herstart." + (old
      ? " Toch niet wisselen? Kies bij ‘Model wijzigen’ opnieuw " + old + " en sla op. Herstarten hoeft dan niet." : ""));
}

function projectCard(p) {
  const card = block("box", block("row",
    block("tools", marked(el("span", "mark"), icon("folder")),
      block("", block("name", el("h2", "", titleOf(p)),
        el("span", "tag", p.root ? "Eén model" : p.features.length === 1 ? "1 functie" : p.features.length + " functies")),
        el("small", "", p.id + " · max. " + p.daily_limit + " vragen per dag · ingesteld in " + (p.legacy ? "Home Assistant" : "Home AI")
          + (p.mcp_url ? " · zoekt gegevens op via MCP" : "")))),
    block("tools", button("Aanvragen en test", () => openChat(p), "soft", icon("chat")), button("Secret", () => rotate(p), "outline", icon("key")),
      button("Bewerken", () => editProject(p), "outline", icon("edit")))));
  for (const f of routes(p)) {
    const label = p.root ? "Model voor het hele project" : titleOf(f);
    // A Home Assistant client keeps v1 without this permission; a new project has nothing else.
    const access = p.legacy ? "nieuwe koppeling (v2) " + (f.allowed ? "aan" : "uit")
      : f.allowed ? "toepassing heeft toegang" : "geen toegang";
    const about = block("", marked(el("strong", "name", label), icon(p.root ? "layers" : f.kind === "chat" ? "chat" : "tag")),
      f.provider ? block("name", badge(f), el("small", "", (providers[f.provider] && !["local", "custom"].includes(f.provider)
        ? providers[f.provider] + " · " : "") + f.model)) : el("small", "", "Geen model"),
      el("small", "", (f.kind === "chat" ? "Chat" : "Kiest uit een lijst") + " · " + access
        + (f.id && p.default === f.id ? " · Standaardfunctie" : "")
        + (p.legacy && f.id === (p.v1 || "") ? " · gebruikt door de bestaande koppeling (v1)" : "")));
    if (!p.legacy && !f.allowed) about.append(info("warn", "Nog geen toegang",
      "Je toepassing kan dit model nog niet gebruiken. Klik op ‘Model wijzigen’ en zet ‘De toepassing mag dit model gebruiken’ aan."));
    const row = block("row assignment", about);
    const tools = block("tools");
    if (f.id) tools.append(button("Aanvragen en test", () => openChat(p, f.id), "soft", icon("chat")));
    tools.append(button("Model wijzigen", () => editProject(p, false, f.id), "outline", icon("edit")));
    row.append(tools);
    card.append(row);
  }
  if (pending(p)) card.append(restartBox(p));
  card.append(block("tools", button("Functie toevoegen", () => editProject(p, true), "outline", icon("plus"))));
  return card;
}

function projectsPage() {
  heading("Projecten", "Kies per project of functie welk AI-model je gebruikt.",
    button("Nieuw project", () => editProject(), "", icon("plus")));
  const cards = block("stack", ...state.projects.map(projectCard));
  if (!state.projects.length) cards.append(block("box", el("h2", "", "Nog geen projecten"),
    el("p", "muted", "Installeer een lokaal model of stel een cloudsleutel in. Maak daarna een project voor je toepassing.")));
  const local = readyModels();
  const keys = Object.keys(state.providers).filter(k => state.providers[k]);
  const side = block("stack", block("box", el("h2", "", "Beschikbare modellen"),
    el("p", "hint", local.length + " lokaal geïnstalleerd"), ...local.map(m => marked(el("small", "name", m.id), icon("cube"))),
    block("tools", button("Lokale modellen", () => navigate("local"), "outline", icon("local"))),
    el("p", "assignment hint", keys.map(k => providers[k]).join(", ") || "Geen cloudsleutels ingesteld"),
    block("tools", button("Cloudmodellen", () => navigate("cloud"), "outline", icon("cloud")))),
    block("box", el("h2", "", "Eén secret per project"),
      el("p", "hint", "Een secret is het wachtwoord van je toepassing. Elk project heeft er één, en één daglimiet, ook voor testchats. Deel een secret nooit met een andere toepassing.")),
    privacy());
  panel.append(block("grid", cards, side));
}

function uses(provider, model) {
  const matches = [];
  for (const p of state.projects) {
    const assignments = [...routes(p)];
    if (pending(p)) assignments.push(p.active);
    for (const f of assignments) {
      if (f.provider !== provider || (model && f.model !== model)) continue;
      matches.push(titleOf(p) + (f === p.active ? " · nog in gebruik tot Home AI herstart" : f.id ? " › " + titleOf(f) : "") + " · " + f.model);
    }
  }
  return matches;
}

function modelCard(mark, title, status, dep, ...tools) {
  return block("box", block("row", block("tools", marked(el("span", "mark"), mark), block("", el("h2", "", title), el("small", "", status))),
    block("tools", ...tools)),
    block("assignment", el("strong", "", dep.length ? "In gebruik door" : "Niet in gebruik"),
      ...dep.map(s => marked(el("small", "name", s), icon("route"))),
      ...(dep.length && tools.some(t => t.disabled) ? [el("small", "", "Verwijderen kan pas als geen project dit nog gebruikt.")] : [])));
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
      ? "Modelbestand al aanwezig · geen nieuwe download" : mb(plan.total - plan.engineSize) + " van Hugging Face"));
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
  if (!e.configured) return el("p", "notice", "Lokale modellen werken niet met deze versie van Home AI op dit toestel. Dit kun je niet zelf oplossen: kijk of er een update van Home AI is. Cloudmodellen werken wel.");
  if (e.busy) return el("p", "hint", "Bezig met downloaden en controleren…");
  if (e.error) return el("p", "notice", (errors[e.error] || "Download, controle of start van de engine mislukt.")
    + (e.build ? " De vorige versie blijft beschikbaar." : " Probeer de installatie opnieuw."));
  return el("p", "hint", e.build ? "Alle lokale modellen delen deze engine." : "De engine is het programma dat lokale modellen uitvoert. Je installeert hem samen met je eerste model.");
}

function settingsPage() {
  const e = state.engine, dep = uses("local");
  const saved = state.local.filter(m => m.status === "installed");
  const size = saved.reduce((n, m) => n + m.size, 0);
  heading("Instellingen", "De engine is het programma dat lokale modellen uitvoert. Hier werk je hem bij of verwijder je hem.");
  const tools = block("tools");
  if (e.build) {
    const update = button("Bijwerken", () => installation());
    const remove = button("Verwijderen", () => confirmDelete("Engine verwijderen",
      "Je modelbestanden blijven bewaard. Je kunt ze pas weer gebruiken nadat je de engine opnieuw hebt geïnstalleerd.",
      "Engine verwijderen", "remove_engine", {}, "Engine verwijderd."), "danger");
    update.disabled = e.busy;
    remove.disabled = e.busy || dep.length > 0;
    tools.append(update, remove);
  }
  tools.append(button("Lokale modellen", () => navigate("local"), "soft"));
  panel.append(block("box", block("row", block("", el("h2", "", "Lokale AI"), el("small", "", hardware())), tools),
    block("stats assignment", tile("Engine", e.build ? engineName(e) : "Niet geïnstalleerd", mb(e.size)),
      tile("Modellen", mb(size), saved.length === 1 ? "1 gecontroleerd modelbestand" : saved.length + " gecontroleerde modelbestanden"),
      tile("Opslag in gebruik", mb(e.size + size), "Engine en modellen")),
    engineNotice(), ...dep.map(v => el("small", "", v)),
    el("p", "hint", "Een lopend antwoord wordt nooit onderbroken. Verwijderen kan pas als geen project nog een lokaal model gebruikt.")));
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
      const install = button(installed ? "Engine installeren" : "Installeren", () => installation(m), "", icon("install"));
      install.disabled = !e.configured || e.busy || ["verifying", "installing"].includes(m.status);
      tools.push(install);
    }
    if (installed) {
      const remove = button("Verwijderen", () => confirmDelete("Model verwijderen",
        m.id + " (" + mb(m.size) + ") wordt van deze machine gewist. Om het weer te gebruiken moet je het opnieuw downloaden.",
        "Model verwijderen", "remove", { id: m.id }, "Model verwijderd."), "danger", icon(dep.length ? "lock" : "trash"));
      remove.disabled = e.busy || dep.length > 0;
      tools.push(remove);
    }
    const label = installed && !e.build ? "Model aanwezig · engine ontbreekt" : labels[m.status];
    list.append(modelCard(icon("cube"), m.id, label + " · " + mb(m.size), dep, ...tools));
  }
  panel.append(list, privacy(), el("p", "hint", "De engine (llama.cpp) laadt één model tegelijk op de processor."));
}

function keyDialog(provider) {
  const token = state.token;
  const key = input("", "password");
  key.autocomplete = "new-password";
  key.required = true;
  const form = el("form");
  form.append(field("API-sleutel", key, "Je maakt een sleutel aan op de website van " + providers[provider] + ". Home AI controleert hem en bewaart hem alleen op deze machine."),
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
    const tools = [button(enabled ? "Vervangen" : "Sleutel instellen", () => keyDialog(provider), "", icon("key"))];
    if (enabled) {
      tools.push(button("Controleren", () => save("provider", { provider, action: "check" }, "De aanbieder accepteert de sleutel."),
        "outline", icon("check")));
      const remove = button("Verwijderen", () => confirmDelete("Sleutel verwijderen",
        "De sleutel van " + providers[provider] + " wordt gewist. Modellen van deze aanbieder kun je pas weer kiezen nadat je opnieuw een sleutel instelt.",
        "Sleutel verwijderen", "provider", { provider, action: "remove" }, "Sleutel verwijderd."), "danger", icon(dep.length ? "lock" : "trash"));
      remove.disabled = dep.length > 0;
      tools.push(remove);
    }
    list.append(modelCard(icon("cloud"), providers[provider], enabled ? "Sleutel ingesteld" : "Geen sleutel", dep, ...tools));
  }
  if (state.custom) list.append(modelCard(icon("local"), "Eigen server", "Wijzig je in Home Assistant, bij de configuratie van Home AI", uses("custom")));
  panel.append(list, info("", "Wat is een API-sleutel?",
    "Daarmee stelt Home AI namens jou vragen aan de aanbieder. Die rekent het gebruik aan op jouw account.",
    "De tekst die je toepassing stuurt, gaat via internet naar die aanbieder."));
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

function field(label, control, hint) {
  const n = el("label");
  if (control.type === "checkbox") n.append(control, " " + label);
  else n.append(label, control);
  if (hint) n.append(el("small", "", hint));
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
    box.append(el("legend", "", "Functie"), block("formgrid",
      field("ID van de functie", id, "Dit stuurt je toepassing mee. Later niet te wijzigen."),
      field("Naam op deze pagina", name, "Mag leeg blijven.")));
  } else box.append(el("legend", "", "Model voor het hele project"));
  const kind = select([["choose", "Kiezen uit een lijst van de toepassing"], ["chat", "Vrij antwoorden (chat)"]], f.kind || (legacy ? "choose" : "chat"));
  kind.disabled = legacy && !split;
  const tokens = input(f.max_tokens, "number");
  tokens.min = "1";
  tokens.max = "65536";
  const limit = field("Hoogstens tokens per antwoord", tokens, "Een token is een stukje van een woord. Nadenken telt mee. Leeg is de standaard: 1024, of 2048 voor Gemini 4. Antwoorden boven ongeveer 8000 tekens weigert Home AI altijd.");
  const effort = select([["", "Standaard"], ["minimal", "Minimaal"], ["low", "Laag"], ["medium", "Gemiddeld"], ["high", "Hoog"], ["xhigh", "Extra hoog"]], f.reasoning_effort);
  const level = field("Denkniveau", effort, "Hoger denkt langer na en kost meer tokens. Home AI wacht hoogstens 60 seconden op een antwoord. Standaard is laag voor Gemini 4; andere modellen kiezen zelf. Niet elk model kent elk niveau: test het na het opslaan.");
  const prompt = el("textarea");
  prompt.value = f.prompt || "";
  const rules = field("Systeemprompt", prompt, "Vaste regels voor elk antwoord: de rol, de lengte, wat niet mag. Je toepassing kan er per vraag iets aan toevoegen, zoals de datum. Laat je dit leeg, dan krijgt het model alleen de regels die je toepassing zelf stuurt.");
  // Only for a model elsewhere, and only a chat answer has a limit to set.
  const showTuning = () => {
    rules.hidden = kind.value !== "chat";
    level.hidden = effort.disabled = ["", "local"].includes(provider.value);
    limit.hidden = tokens.disabled = effort.disabled || kind.value !== "chat";
  };
  const allowed = check(f.allowed), note = el("small", "notice"), where = el("small");
  kind.addEventListener("change", () => {
    if (allowed.checked) note.textContent = "De toegang staat weer uit. Zet het vinkje opnieuw aan als dat mag.";
    allowed.checked = false;
    showTuning();
    changed();
  });
  const installed = readyModels();
  const available = availableProviders();
  if (f.provider && !available.includes(f.provider)) available.push(f.provider);
  const provider = select([["", "Kies een aanbieder"], ...available.map(k => [k, k === "custom" || k === "local" ? providers[k] : "Cloud · " + providers[k]])], f.provider);
  provider.required = true;
  const holder = block("");
  let model;
  function models() {
    const chosen = provider.value;
    const original = chosen === f.provider ? f.model : "";
    where.textContent = !chosen ? "" : chosen === "local" ? "Je vragen blijven op deze machine."
      : chosen !== "custom" ? "De tekst die je toepassing stuurt, gaat via internet naar " + providers[chosen] + ". Dat kan geld kosten."
      : state.custom.external ? "De tekst gaat via internet naar je eigen server." : "De tekst gaat naar je eigen server in je netwerk.";
    if (chosen === "local") {
      const choices = installed.map(m => [m.id, m.id]);
      if (original && !choices.some(([id]) => id === original)) choices.push([original, original + " · niet beschikbaar"]);
      model = select([["", "Kies een model"], ...choices], original);
    } else {
      model = input(original || (chosen === "custom" ? state.custom.model : ""));
      model.placeholder = "Naam van het model, exact zoals bij de aanbieder";
    }
    model.required = true;
    holder.replaceChildren(field("Model", model));
    showTuning();
  }
  provider.addEventListener("change", models);
  models();
  box.append(block("formgrid", field("Aanbieder", provider), holder), where, field("Wat doet het model?", kind), note, rules, block("formgrid", level, limit),
    field("De toepassing mag dit model gebruiken", allowed, legacy
      ? "Alleen voor de nieuwe koppeling (v2). De bestaande koppeling (v1) werkt ook zonder dit vinkje."
      : "Staat dit uit, dan wordt je toepassing geweigerd. Zelf testen kan wel."));
  if (split) box.append(button("Functie verwijderen", remove, "danger"));
  return { box, id, kind, read: () => ({ id: split ? id.value : "", name: name.value.trim(), kind: kind.value,
    provider: provider.value, model: model.value.trim(), allowed: allowed.checked,
    max_tokens: tokens.disabled ? undefined : Number(tokens.value) || undefined,
    reasoning_effort: effort.disabled ? undefined : effort.value || undefined,
    prompt: kind.value === "chat" ? prompt.value.trim() || undefined : undefined }) };
}

function editProject(p, add = false, focusID) {
  const token = state.token;
  const form = el("form"), id = identifier(p?.id), name = input(p?.name);
  const limit = input(p?.daily_limit || 300, "number"), show = check(p?.show_requests);
  limit.min = "1";
  limit.max = "5000";
  limit.required = true;
  const mcp = input(p?.mcp_url, "url");
  const leaves = info("warn", "Waar gaan de gegevens heen?",
    "Tijdens een vraag haalt Home AI gegevens op bij deze toepassing en stuurt die naar het gekozen model. Bij een cloudmodel verlaten ze je huis.");
  const readers = info("warn", "Beheerders kunnen meelezen",
    "Beheerders van Home Assistant kunnen de vragen, de antwoorden en wat het model opvroeg lezen, ook van andere gebruikers van de toepassing. De opgevraagde gegevens zelf staan er niet bij.");
  const warn = () => {
    leaves.hidden = !mcp.value.trim();
    readers.hidden = leaves.hidden || !show.checked;
  };
  mcp.addEventListener("input", warn);
  show.addEventListener("change", warn);
  warn();
  const profile = select([["", "Geen (alleen chatten)"], ...state.profiles.map(v => [v, v])], p?.profile);
  profile.disabled = show.disabled = limit.disabled = Boolean(p?.legacy);
  form.append(block("formgrid", field("ID van het project", id, "Korte vaste naam zonder spaties. Later niet te wijzigen."),
      field("Naam op deze pagina", name, "Mag leeg blijven.")),
    block("formgrid", field("Hoogstens vragen per dag", limit, "Voorkomt onverwachte kosten. Testchats en mislukte vragen tellen mee. Met een MCP-adres kan één vraag tot 5 keer tellen."),
      field("Instructies voor de toepassing", profile, "Alleen nodig als de toepassing het model uit een lijst laat kiezen. Kies dan de instructies van die toepassing.")),
    field("Vragen en antwoorden tonen bij Aanvragen", show, "Er kunnen namen in staan. De tekst wordt niet op schijf bewaard. Als je dit wijzigt, wordt de lijst leeg."),
    field("MCP-adres van de toepassing", mcp, "Laat leeg als je toepassing er geen heeft. Je vindt het in het log van de toepassing: neem het volledig over, van http tot en met /mcp."),
    leaves, readers);
  if (p?.legacy) form.append(info("warn", "Dit project komt uit Home Assistant",
    "Instructies, daglimiet en het tonen van tekst wijzig je daar: Instellingen → Add-ons (of Apps) → Home AI → Configuratie. Herstart Home AI daarna.",
    "Kies je hier een ander model voor de bestaande koppeling, dan geldt dat ook pas na een herstart."));
  if (!availableProviders().length) form.prepend(info("warn", "Er is nog geen model om te kiezen",
    "Stel eerst een sleutel in bij Cloudmodellen of installeer een model bij Lokale modellen.",
    block("tools", button("Cloudmodellen", () => { dialog.close(); navigate("cloud"); }, "outline", icon("cloud")),
      button("Lokale modellen", () => { dialog.close(); navigate("local"); }, "outline", icon("local")))));
  const fields = block("stack"), defaults = block("formgrid");
  let split = Boolean(p?.features), rows = [], unnamed, v1;
  function rebuildDefaults() {
    defaults.replaceChildren();
    if (!split) return;
    const options = rows.filter(row => row.id.value).map(row => [row.id.value, row.id.value]);
    unnamed = select([["", "Kies een functie"], ...options], unnamed?.value ?? p?.default);
    unnamed.required = true;
    defaults.append(field("Standaardfunctie", unnamed, "Wordt gebruikt als de toepassing niet zegt welke functie ze wil."
      + (p?.legacy ? " Geldt niet voor de bestaande koppeling (v1)." : "")));
    if (p?.legacy) {
      const choices = options.filter(([v]) => rows.some(r => r.id.value === v && r.kind.value === "choose"));
      v1 = select([["", "Kies een functie"], ...choices], v1?.value ?? p.v1);
      v1.required = true;
      defaults.append(field("Functie voor de bestaande koppeling (v1)", v1, "Hiermee werkt je toepassing nu. Een ander model geldt pas na een herstart."));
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
      // A chosen model stays as the first function; the one asked for comes beside it.
      if (original.provider) {
        rows[0].box.firstChild.after(el("small", "", "Dit was het model voor het hele project. Geef het nu ook een ID."));
        append({});
      }
    } else append({});
    rebuildDefaults();
    rows.at(-1).id.focus();
  }
  for (const f of p ? routes(p) : [{}]) append(f);
  rebuildDefaults();
  form.append(fields, button("Functie toevoegen", addFeature, "outline", icon("plus")), defaults,
    el("small", "", "Gebruikt je toepassing AI voor verschillende dingen? Geef elk onderdeel een functie met een eigen model; je toepassing stuurt dan het ID van de functie mee. Verwijder alle functies om weer één model voor het hele project te gebruiken."),
    el("button", "", p ? "Opslaan" : "Project maken"));
  form.addEventListener("submit", ev => {
    ev.preventDefault();
    const assignments = rows.map(r => r.read());
    if (!profile.value && assignments.some(f => f.kind === "choose")) {
      byId("problem").textContent = "Je koos ‘Kiezen uit een lijst’. Kies dan bovenaan ook de instructies voor je toepassing.";
      return;
    }
    if (assignments.some(f => new TextEncoder().encode(f.prompt || "").length > 4096)) {
      byId("problem").textContent = "De systeemprompt is te lang. Er passen 4096 tekens in; een letter met een accent telt voor twee.";
      return;
    }
    const routing = split ? { features: assignments, default: unnamed.value, v1: v1?.value || "" } : { root: assignments[0] };
    save(p ? "update" : "create", { id: id.value, name: name.value.trim(), daily_limit: Number(limit.value),
      profile: profile.value, show_requests: show.checked, mcp_url: mcp.value.trim(), ...routing }, "Project opgeslagen.", token);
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
  testing.replaceChildren(block("box",
    el("p", "hint", "Hier test je of het model antwoordt, niet of je toepassing goed werkt. Je laatste drie berichten gaan mee als context. Elk bericht telt voor de daglimiet. Het gesprek blijft alleen in dit browsertabblad."
      + (f.prompt ? " De systeemprompt van deze functie gaat mee, maar niet wat je toepassing er per vraag aan toevoegt." : "")
      + (p.mcp_url ? " De testchat kan niets opzoeken in de toepassing: dat kan alleen een vraag uit de toepassing zelf." : "")),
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
    (!id && p.features ? "Standaardfunctie: " + titleOf(f) + " · " : "") + target(f),
    button("Terug naar projecten", () => navigate("projects")));
  panel.append(block("tools", button("Aanvragen", () => openChat(p, id), test ? "outline" : "", icon("route")),
    button("Testchat", () => openChat(p, id, true), test ? "" : "outline", icon("chat"))));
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
