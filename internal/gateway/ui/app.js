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
    tile("Vragen vandaag", nf.format(s.callsToday) + " / " + nf.format(s.dailyCap), "aan de aanbieder, limiet per dag"),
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
  head.append(el("span", null, when(e.at)), el("span", "badge " + o.tone, o.label));
  card.append(head);
  if (showText) {
    const qa = el("div", "qa");
    qa.append(renderQuestion(e, order), renderAnswer(e, o));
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
  const entries = data.entries || [];
  const order = data.fieldOrder || [];
  document.getElementById("list").replaceChildren(
    ...(entries.length
      ? entries.map((e) => renderCard(e, data.showText, order))
      : [el("p", "muted", names.length ? "Nog geen vragen van deze client sinds de add-on startte." : "Er zijn geen clients ingesteld in de opties van de add-on.")]),
  );
}

async function load() {
  const notice = document.getElementById("notice");
  const asked = current;
  try {
    const r = await fetch("./api/log" + (asked ? "?client=" + encodeURIComponent(asked) : ""), { cache: "no-store" });
    if (!r.ok) {
      // Not a client of this add-on (any more): the next refresh shows the first. Only for the request that is
      // still the current one: a late 400 for an earlier choice must not wipe a newer one.
      if (r.status === 400 && asked === current) current = "";
      throw new Error("status " + r.status);
    }
    const data = await r.json();
    if (asked !== current) return; // another client was chosen while this answer was on its way
    current = data.client || "";
    render(data);
    notice.textContent = "";
    document.getElementById("updated").textContent = "Bijgewerkt om " + new Date().toLocaleTimeString("nl-BE");
  } catch (err) {
    notice.textContent = "Vernieuwen mislukt (" + err.message + "). Het volgende lukt misschien wel.";
  }
}

document.getElementById("refresh").addEventListener("click", load);
document.getElementById("client").addEventListener("change", (ev) => { current = ev.target.value; load(); });
// While the page is open it refreshes every 10 seconds, and at once when it comes back into view.
setInterval(() => { if (!document.hidden) load(); }, 10000);
document.addEventListener("visibilitychange", () => { if (!document.hidden) load(); });
load();
