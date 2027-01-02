const view = document.getElementById("view");
const errorBox = document.getElementById("error");
let cleanup = () => {};

// h builds DOM nodes; strings always become text, never markup.
function h(tag, attrs = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (v !== false && v != null) el.setAttribute(k, v === true ? "" : v);
  }
  el.append(...children.flat().filter(c => c != null && c !== false));
  return el;
}

// show replaces the page; replaceChildren alone would print "null" for absent parts.
const show = (...children) => view.replaceChildren(...children.flat().filter(c => c != null && c !== false));

function showError(e) {
  errorBox.textContent = e?.message ?? String(e);
  errorBox.hidden = !e;
}

async function api(path, method = "GET", body) {
  const res = await fetch("/api" + path, { method, body: body && JSON.stringify(body), headers: body ? { "Content-Type": "application/json" } : {} });
  if (res.status === 401) { location.href = "/auth/login"; throw new Error("sign in"); }
  const json = res.headers.get("content-type")?.includes("json") ? await res.json() : null;
  if (!res.ok) throw new Error(json?.error ?? res.statusText);
  return json;
}

const act = fn => async ev => {
  ev?.preventDefault();
  const btn = ev?.submitter ?? ev?.currentTarget;
  if (btn) btn.disabled = true;
  try { showError(); await fn(ev); } catch (e) { showError(e); } finally { if (btn) btn.disabled = false; }
};

const STATUS = { planned: "план", dialing: "набор", ringing: "звонок", talking: "разговор", on_hold: "ожидание на линии", waiting_owner: "нужен ваш ответ", takeover: "говорите вы", ending: "завершение", summarizing: "саммари", done: "завершён", failed: "не удался" };
const RESULT = { success: "успех", partial: "частично", failed: "неудача", stopped: "остановлен", no_consent: "без согласия", not_answered: "не ответили" };
const MODE = { phone: "Телефон", sim: "Репетиция: собеседник-ИИ", sim_manual: "Репетиция: собеседника играю я" };
const clock = s => `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
const when = c => new Date(c.created_at).toLocaleString("ru", { dateStyle: "short", timeStyle: "short" });
const lineEl = (l, cls = "") => h("div", { class: `line ${l.speaker} ${cls}` }, h("div", { class: "muted" }, { agent: "Агент", callee: "Собеседник", owner: "Вы", system: "" }[l.speaker]), l.text);
const field = (label, el) => h("label", {}, label, el);
const list = (title, items) => items?.length ? [h("h3", {}, title), h("ul", {}, items.map(i => h("li", {}, i)))] : null;

async function newCall(prefill = {}) {
  const [status, contacts] = await Promise.all([api("/status"), api("/contacts")]);
  const mode = h("select", { name: "mode" }, Object.entries(MODE).filter(([k]) => k !== "phone" || status.phone).map(([k, v]) => h("option", { value: k }, v)));
  const number = h("input", { name: "number", type: "tel", placeholder: "030 1234567" });
  const contact = h("input", { name: "contact", placeholder: "Hausverwaltung" });
  const picker = h("select", { onchange: e => { const c = contacts[e.target.value]; if (c) { number.value = c.number; contact.value = c.name; } } },
    h("option", { value: "" }, "—"), contacts.map((c, i) => h("option", { value: i }, `${c.name} ${c.number}`)));
  const task = h("textarea", { name: "task", rows: 4, required: true });
  const instructions = h("textarea", { name: "instructions", rows: 3, placeholder: "Номер клиента, удобное время, что можно подтверждать" });
  const language = h("select", { name: "language" }, [["de", "Deutsch"], ["en", "English"], ["ru", "Русский"]].map(([v, t]) => h("option", { value: v }, t)));
  mode.value = prefill.mode ?? mode.options[0].value;
  number.value = prefill.number ?? ""; contact.value = prefill.contact ?? ""; task.value = prefill.task ?? "";
  instructions.value = prefill.instructions ?? ""; language.value = prefill.language ?? "de";
  const plan = h("div");
  const form = h("form", { onsubmit: act(async () => {
    plan.replaceChildren(h("p", { class: "muted" }, "Составляю план…"));
    let c;
    try { c = await api("/calls", "POST", Object.fromEntries(new FormData(form))); }
    catch (e) { plan.replaceChildren(); throw e; }
    plan.replaceChildren(planCard(c));
  }) },
    field("Режим", mode),
    field("Контакт из списка", picker),
    h("div", { class: "row" }, field("Номер", number), field("Кому звоним", contact)),
    field("Задача", task), field("Дополнительные инструкции и факты", instructions), field("Язык разговора", language),
    h("button", { class: "primary" }, "Составить план"));
  show(
    h("p", { class: "muted" }, status.phone ? (status.registered ? "Telekom: зарегистрирован" : "Telekom: нет регистрации " + (status.phone_error ?? "")) : "Телефонная линия не настроена, доступны репетиции.",
      ` · ИИ за месяц ≈ $${status.month_cost_usd.toFixed(2)} из $${status.budget_usd}`),
    form, plan);
}

function planCard(c) {
  return h("div", { class: "card" },
    h("h3", {}, "План разговора"), h("p", {}, c.plan.goal), h("p", { class: "muted" }, "Начало: " + c.plan.opening),
    h("ol", {}, c.plan.steps.map(s => h("li", {}, s))),
    list("Чего не хватает (добавьте в инструкции и составьте план заново)", c.plan.questions),
    h("button", { class: "primary", onclick: act(async () => { await api(`/calls/${c.id}/approve`, "POST"); location.hash = "#call/" + c.id; }) },
      c.mode === "phone" ? `Подтверждаю: позвонить ${c.number}` : "Начать репетицию"));
}

async function live(id, call) {
  const state = h("h2"), timer = h("p", { class: "muted" }), log = h("div"), partial = h("div"), question = h("div");
  let started = 0, audio;
  const send = (command, body) => api(`/calls/${id}/${command}`, "POST", body);
  const textForm = (label, command) => {
    const input = h("input", { required: true, placeholder: label });
    return h("form", { class: "row", onsubmit: act(async () => { await send(command, { text: input.value }); input.value = ""; }) }, input, h("button", {}, "Отправить"));
  };
  async function takeover() {
    const mic = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true } });
    const ctx = new AudioContext({ sampleRate: 8000 });
    await ctx.audioWorklet.addModule("/worklet.js");
    await send("takeover");
    const ws = new WebSocket(`${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/api/calls/${id}/audio`);
    ws.binaryType = "arraybuffer";
    const node = new AudioWorkletNode(ctx, "mic");
    node.port.onmessage = e => ws.readyState === WebSocket.OPEN && ws.send(e.data);
    ctx.createMediaStreamSource(mic).connect(node);
    let next = 0;
    ws.onmessage = e => {
      const pcm = new Int16Array(e.data), buf = ctx.createBuffer(1, pcm.length, 8000);
      buf.getChannelData(0).set(Float32Array.from(pcm, s => s / 32768));
      const src = ctx.createBufferSource(); src.buffer = buf; src.connect(ctx.destination);
      next = Math.max(next, ctx.currentTime + 0.05); src.start(next); next += buf.duration;
    };
    audio = () => { ws.close(); mic.getTracks().forEach(t => t.stop()); ctx.close(); audio = null; };
  }
  show(state, timer, h("p", {}, call.contact || call.number),
    h("div", { class: "row" },
      h("button", { class: "danger", onclick: act(() => send("hangup")) }, "Завершить звонок"),
      call.mode === "phone" && h("button", { onclick: act(takeover) }, "Взять разговор на себя")),
    question, log, partial, call.mode === "sim_manual" && textForm("Реплика за собеседника", "say"));
  const es = new EventSource(`/api/calls/${id}/events`);
  // A reconnect replays the whole conversation.
  es.onopen = () => log.replaceChildren();
  es.onmessage = e => {
    const u = JSON.parse(e.data);
    if (u.type === "state") {
      state.textContent = STATUS[u.status] ?? u.status;
      if (u.seconds && !started) started = Date.now() - u.seconds * 1000;
      if (u.status === "ringing" || u.status === "dialing") started = 0;
      else if (!started && u.status === "talking") started = Date.now();
      question.replaceChildren(...(u.status === "waiting_owner" ? [h("div", { class: "card" }, h("strong", {}, u.question), textForm("Ваш ответ", "answer"))] : []));
    } else if (u.type === "line") { partial.replaceChildren(); log.append(lineEl(u.line)); }
    else if (u.type === "partial") partial.replaceChildren(lineEl(u.line, "partial"));
    else if (u.type === "end") { es.close(); route(); }
  };
  es.onerror = () => { if (es.readyState === EventSource.CLOSED) route(); };
  const tick = setInterval(() => timer.textContent = started ? clock(Math.floor((Date.now() - started) / 1000)) : "", 500);
  cleanup = () => { es.close(); clearInterval(tick); audio?.(); };
}

async function details(id) {
  const { call: c, lines, active } = await api(`/calls/${id}`);
  if (active) return live(id, c);
  const s = c.summary;
  show(
    h("h2", {}, c.contact || c.number || "Репетиция"),
    h("p", { class: "muted" }, [when(c), MODE[c.mode], c.number, STATUS[c.status], RESULT[c.result], clock(c.duration_seconds), `≈ $${c.cost_usd.toFixed(3)}`].filter(Boolean).join(" · ")),
    h("p", {}, c.task),
    c.status === "planned" ? planCard(c) : null,
    c.error ? h("p", { class: "muted" }, "Техническая информация: " + c.error) : null,
    s ? h("div", { class: "card" }, h("h3", {}, "Саммари"), h("p", {}, s.done),
      list("Что ответили", s.answers), list("Договорённости", s.agreements), list("Сроки", s.deadlines),
      list("Что сделать дальше", s.next_actions), list("Открытые вопросы", s.open_questions)) : null,
    lines.length ? h("div", {}, h("h3", {}, "Транскрипция"), lines.map(l => lineEl(l))) : h("p", { class: "muted" }, "Транскрипция не сохранялась."),
    h("div", { class: "row" },
      h("button", { onclick: () => { history.pushState(null, "", "#new"); newCall(c).catch(showError); } }, "Повторить (новый план)"),
      h("button", { class: "danger", onclick: act(async () => { if (confirm("Удалить звонок и транскрипцию?")) { await api(`/calls/${id}`, "DELETE"); location.hash = "#history"; } }) }, "Удалить")));
}

async function historyView() {
  const calls = await api("/calls");
  const search = h("input", { type: "search", placeholder: "Поиск по контакту, номеру, теме" });
  const filter = h("select", {}, h("option", { value: "" }, "Все результаты"), Object.entries(RESULT).map(([v, t]) => h("option", { value: v }, t)));
  const out = h("div");
  const render = () => out.replaceChildren(...calls
    .filter(c => (!filter.value || c.result === filter.value) && `${c.contact} ${c.number} ${c.task}`.toLowerCase().includes(search.value.toLowerCase()))
    .map(c => h("a", { class: "item", href: "#call/" + c.id },
      h("strong", {}, c.contact || c.number || "Репетиция"), h("div", {}, c.task.slice(0, 120)),
      h("div", { class: "muted" }, [when(c), STATUS[c.status], RESULT[c.result], clock(c.duration_seconds), `≈ $${c.cost_usd.toFixed(3)}`].filter(Boolean).join(" · ")))));
  search.oninput = filter.onchange = render;
  show(h("div", { class: "row" }, search, filter), out);
  render();
}

async function settings() {
  const [status, contacts] = await Promise.all([api("/status"), api("/contacts")]);
  const days = h("input", { type: "number", min: 1, max: 3650, value: status.retention_days });
  const name = h("input", { required: true, placeholder: "Название" }), number = h("input", { required: true, type: "tel", placeholder: "Номер" });
  show(
    h("form", { class: "card", onsubmit: act(async () => { await api("/settings", "PUT", { retention_days: Number(days.value) }); }) },
      field("Хранить звонки, дней", days), h("button", {}, "Сохранить")),
    h("div", { class: "card" }, h("h3", {}, "Контакты"),
      contacts.map(c => h("div", { class: "row" }, h("span", {}, `${c.name} ${c.number}`),
        h("button", { onclick: act(async () => { await api(`/contacts/${c.id}`, "DELETE"); await settings(); }) }, "Удалить"))),
      h("form", { class: "row", onsubmit: act(async () => { await api("/contacts", "POST", { name: name.value, number: number.value }); await settings(); }) }, name, number, h("button", {}, "Добавить"))));
}

function route() {
  cleanup(); cleanup = () => {};
  showError();
  const [page, id] = location.hash.slice(1).split("/");
  const run = page === "history" ? historyView() : page === "settings" ? settings() : page === "call" ? details(id) : newCall();
  run.catch(showError);
}
addEventListener("hashchange", route);
route();
