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
  none: { label: "Geen categorie", tone: "none", answer: "Het model koos geen categorie." },
  rejected: { label: "Afgewezen antwoord", tone: "warn",
    answer: "Het antwoord was geen categorie van de lijst en is genegeerd." },
  daily_limit: { label: "Dagelijkse limiet", tone: "warn", answer: "Niet gevraagd: de dagelijkse limiet is bereikt." },
  provider_error: { label: "Fout bij aanbieder", tone: "bad", answer: "De aanbieder gaf geen bruikbaar antwoord." },
  timeout: { label: "Time-out", tone: "bad", answer: "De aanbieder antwoordde niet op tijd." },
};
// Refused requests are counted, never listed.
const COUNTED = {
  auth_failed: { label: "Verkeerd geheim (401)", tone: "warn" },
  bad_request: { label: "Ongeldige vraag (400)", tone: "warn" },
};
const DIRECTIONS = { in: "Ontvangen", out: "Betaald" };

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
    a.append(el("div", "big", e.answerLabel || DASH), el("div", "muted small", "categorie " + (e.answerId || DASH)));
  } else {
    a.append(el("div", "text", o.answer || DASH));
  }
  return a;
}

function renderQuestion(e) {
  const q = el("div");
  const f = e.fields || {};
  const n = e.options || 0;
  q.append(el("div", "k", "Vraag"), el("div", "big", f.counterparty || DASH));
  q.append(el("div", f.communication ? "text" : "text muted", f.communication || "geen mededeling"));
  q.append(el("div", "muted small", n + (n === 1 ? " categorie" : " categorieën") + " aangeboden"));
  return q;
}

function renderCard(e, showText) {
  const o = OUTCOMES[e.outcome] || { label: String(e.outcome), tone: "none" };
  const card = el("article", "card");
  const head = el("header");
  head.append(el("span", null, when(e.at) + " · " + (DIRECTIONS[(e.fields || {}).direction] || DASH)), el("span", "badge " + o.tone, o.label));
  card.append(head);
  if (showText) {
    const qa = el("div", "qa");
    qa.append(renderQuestion(e), renderAnswer(e, o));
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

function render(data) {
  document.getElementById("stats").replaceChildren(...renderStats(data.stats));
  const entries = data.entries || [];
  document.getElementById("list").replaceChildren(
    ...(entries.length
      ? entries.map((e) => renderCard(e, data.showText))
      : [el("p", "muted", "Nog geen vragen sinds de add-on startte.")]),
  );
}

async function load() {
  const notice = document.getElementById("notice");
  try {
    const r = await fetch("./api/log", { cache: "no-store" });
    if (!r.ok) throw new Error("status " + r.status);
    render(await r.json());
    notice.textContent = "";
    document.getElementById("updated").textContent = "Bijgewerkt om " + new Date().toLocaleTimeString("nl-BE");
  } catch (err) {
    notice.textContent = "Vernieuwen mislukt (" + err.message + "). Het volgende lukt misschien wel.";
  }
}

document.getElementById("refresh").addEventListener("click", load);
// While the page is open it refreshes every 10 seconds, and at once when it comes back into view.
setInterval(() => { if (!document.hidden) load(); }, 10000);
document.addEventListener("visibilitychange", () => { if (!document.hidden) load(); });
load();
