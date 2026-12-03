"use strict";
const $ = (id) => document.getElementById(id);
function el(tag, text, cls) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = text;
  if (cls) node.className = cls;
  return node;
}
function button(text, fn, cls = "quiet") {
  const b = el("button", text, cls);
  b.type = "button";
  b.onclick = fn;
  return b;
}
let settings,
  editing,
  requested = [],
  sequence = 0,
  searches = new Map(),
  activeQuery;
let noticeTimer;
function notify(text) {
  $("notice").textContent = text;
  $("notice").hidden = false;
  clearTimeout(noticeTimer);
  noticeTimer = setTimeout(() => ($("notice").hidden = true), 6200);
}
async function post(path, body, signal) {
  const response = await fetch("/api/" + path, {
    method: "POST",
    signal,
    headers: { "Content-Type": "application/json", "X-Media-Search": "1" },
    body: JSON.stringify(body),
  });
  if (!response.ok)
    throw new Error((await response.json()).error || "Ошибка запроса.");
  return response;
}
function chips() {
  $("chips").replaceChildren(
    ...requested.map((name) => {
      const b = button(
        name + " ×",
        () => {
          requested = requested.filter((n) => n !== name);
          chips();
        },
        "chip",
      );
      b.setAttribute("aria-label", "Убрать чтеца " + name);
      return b;
    }),
  );
  $("modeLabel").hidden = requested.length < 2;
}
function addReader() {
  const name = $("reader").value.trim();
  if (name && !requested.includes(name)) {
    if (requested.length >= 12) {
      notify("Можно выбрать до 12 чтецов.");
      return;
    }
    requested.push(name);
  }
  $("reader").value = "";
  chips();
}
$("addReader").onclick = addReader;
$("reader").onkeydown = (event) => {
  if (event.key === "Enter" && event.currentTarget.value.trim()) {
    event.preventDefault();
    addReader();
  }
};
function formatSize(bytes) {
  if (!(bytes > 0)) return "";
  return bytes >= 1073741824
    ? (bytes / 1073741824).toFixed(1) + " ГБ"
    : Math.ceil(bytes / 1048576) + " МБ";
}
async function download(item, b) {
  b.disabled = true;
  try {
    const response = await post("download", { id: item.download });
    const blob = URL.createObjectURL(await response.blob());
    const a = el("a");
    a.href = blob;
    a.download =
      item.title.replace(/[\\/:*?"<>|]/g, "_").slice(0, 100) + ".torrent";
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(blob), 60000);
  } catch (e) {
    notify(e.message);
  } finally {
    b.disabled = false;
  }
}
function record(item, source, sourceID) {
  const card = el("article", undefined, "record");
  card.append(
    el("span", source + (item.cached ? " · из индекса" : ""), "label"),
    el("h3", item.title),
  );
  if (item.author) card.append(el("p", item.author, "byline"));
  if (item.readers.length) {
    const cast = el("p", "Читают: ", "byline");
    item.readers.forEach((name, i) => {
      if (i) cast.append(", ");
      cast.append(el(item.matched.includes(name) ? "strong" : "span", name));
    });
    card.append(cast);
  }
  const size = formatSize(item.size);
  const meta = [item.duration, size && [item.size_label, size].filter(Boolean).join(" ")].filter(Boolean);
  if (item.download || item.seeds != null || !item.direct)
    meta.push(item.status);
  if (meta.length)
    card.append(el("p", meta.join(" · "), "metadata " + item.state));
  const actions = el("div", undefined, "actions");
  if (item.page_url) {
    const page = el("a", "Открыть на " + source, "dl");
    page.href = item.page_url;
    page.target = "_blank";
    page.rel = "noopener noreferrer";
    page.setAttribute("aria-label", item.title + " — открыть страницу раздачи на " + source + " в браузере");
    page.onclick = async (event) => {
      if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey || event.button !== 0) return;
      event.preventDefault();
      try {
        await post("browser", {source: sourceID, action: "release", id: item.release_id, page: item.page_url});
      } catch (error) {
        notify(error.message + " Ссылку можно открыть через контекстное меню.");
      }
    };
    actions.append(page);
  }
  if (item.download) {
    const b = button("Скачать .torrent", () => download(item, b), item.page_url ? "quiet" : "dl");
    actions.append(b);
  }
  if (item.direct) {
    const a = el("a", "Скачать аудиокнигу", item.download ? "quiet" : "dl");
    a.href = item.direct;
    a.rel = "noreferrer";
    actions.append(a);
  }
  card.append(actions);
  return card;
}
function draw() {
  const statuses = [],
    rows = [], candidates = [];
  let pending = false;
  let incomplete = false;
  for (const [id, state] of searches) {
    const messages = state.pending ? ["Идёт поиск…"] : state.notes;
    if (messages.length) {
      const row = el(
        "div",
        state.name + " · " + messages.join(" "),
        "sourcestatus",
      );
      if (!state.pending && state.failed)
        row.append(button("Повторить", () => runSource(id, sequence)));
      statuses.push(row);
    }
    pending ||= state.pending;
    incomplete ||= !state.pending && state.failed;
    for (const item of state.items) rows.push([item, state.name, id]);
    for (const item of state.candidates || []) candidates.push([item, state.name, id]);
  }
  rows.sort(
    ([a], [b]) =>
      Number(b.state === "live") - Number(a.state === "live") ||
      Number(a.cached) - Number(b.cached),
  );
  $("sourcesStatus").replaceChildren(...statuses);
  $("results").replaceChildren(
    ...rows.map(([item, name, id]) => record(item, name, id)),
  );
  $("unverified").hidden = !candidates.length;
  $("unverifiedTitle").textContent = "Аудиокниги без отметки о русском языке (" + candidates.length + ")";
  $("unverifiedResults").replaceChildren(...candidates.map(([item, name, id]) => record(item, name, id)));
  $("count").textContent = "Найдено: " + (rows.length + candidates.length) + (incomplete ? " · поиск неполный" : "");
  $("empty").hidden = rows.length + candidates.length > 0;
  $("empty").textContent = pending
    ? "Ожидаем ответы источников…"
    : incomplete
      ? "В доступной выдаче совпадений нет. Часть источников ответила с ошибкой."
      : searches.size
        ? "По этому запросу результатов пока нет."
        : "Включите хотя бы один источник в настройках.";
}
async function runSource(id, current) {
  const state = searches.get(id);
  state.request?.abort();
  const request = new AbortController();
  state.request = request;
  state.pending = true;
  draw();
  try {
    const data = await (
      await post("search", { ...activeQuery, source: id }, request.signal)
    ).json();
    if (sequence !== current || state.request !== request) return;
    Object.assign(state, { manual_url: "", candidates: [] }, data);
  } catch (e) {
    if (sequence === current && state.request === request) {
      state.failed = true;
      state.notes = [e instanceof TypeError ? "Нет связи с локальной Фонотекой. Проверьте, запущено ли приложение." : e.message];
    }
  } finally {
    if (sequence === current && state.request === request) {
      state.pending = false;
      draw();
    }
  }
}
function search() {
  addReader();
  if (!$("query").value.trim() && !requested.length) {
    notify("Введите название, автора или имя чтеца.");
    return;
  }
  activeQuery = {
    query: $("query").value.trim(),
    readers: [...requested],
    mode: $("mode").value,
  };
  const current = ++sequence;
  $("unverified").open = true;
  for (const previous of searches.values()) previous.request?.abort();
  searches = new Map(
    settings.sources
      .filter((s) => s.enabled)
      .map((s) => [
        s.id,
        { name: s.name, items: [], notes: [], pending: true },
      ]),
  );
  draw();
  for (const id of searches.keys()) runSource(id, current);
}
$("searchForm").onsubmit = (e) => {
  e.preventDefault();
  if (settings) search();
};
const sessionOperations = new Map();

function sessionControls(source) {
  const panel = el("div", undefined, "session-controls");
  panel.setAttribute("role", "group");
  panel.setAttribute("aria-label", "Аккаунт " + source.name);
  const status = el("span", "", "session-status");
  status.setAttribute("role", "status");
  const external = button("Войти на сайте", async () => {
    external.disabled = true;
    try {
      const result = await (await post("browser", {source: source.id, action: "login"})).json();
      $("settingsMsg").textContent = "Страница входа " + source.name + " открыта " + result.browser + ". Этот вход действует в браузере.";
    } catch (error) {
      $("settingsMsg").textContent = error.message;
    } finally {
      external.disabled = false;
    }
  });
  const login = button("Подключить к поиску", () => change("login"));
  const logout = button("Выйти", () => change("logout"));
  const cancel = button("Отменить вход", () => sessionOperations.get(source.id)?.controller?.abort());
  let saved = false;
  function show(message) {
    const operation = sessionOperations.get(source.id);
    status.textContent = message;
    login.disabled = logout.disabled = Boolean(operation);
    login.textContent = saved ? "Переподключить" : "Подключить к поиску";
    logout.hidden = !saved;
    cancel.hidden = !operation?.controller;
  }
  async function observe(operation) {
    try {
      const result = await operation.promise;
      saved = result.saved;
      show(saved ? "Аккаунт подключён к поиску" : "Поиск без аккаунта");
    } catch (error) {
      show(operation.controller?.signal.aborted ? "Вход отменён." : error.message);
    }
  }
  function change(action) {
    if (sessionOperations.has(source.id)) return;
    const controller = action === "login" ? new AbortController() : null;
    const operation = { controller };
    operation.promise = post("session", {source: source.id, action}, controller?.signal)
      .then(r => r.json())
      .then(result => {
        if (searches.has(source.id)) runSource(source.id, sequence);
        return result;
      }).finally(() => sessionOperations.delete(source.id));
    sessionOperations.set(source.id, operation);
    show(controller ? "Завершите вход в окне трекера." : "Выходим…");
    observe(operation);
  }
  panel.append(status, external, login, logout, cancel);
  const pending = sessionOperations.get(source.id);
  cancel.hidden = !pending?.controller;
  login.disabled = logout.disabled = true;
  logout.hidden = true;
  status.textContent = pending ? "Операция с аккаунтом выполняется…" : "Проверяем вход…";
  observe(pending || {promise: post("session", {source: source.id, action: "status"}).then(r => r.json())});
  return panel;
}

function listSources() {
  $("sourceList").replaceChildren(
    ...editing.map((s) => {
      const row = el("div", undefined, "source"),
        label = el("label"),
        box = el("input");
      box.type = "checkbox";
      box.checked = s.enabled;
      box.onchange = () => (s.enabled = box.checked);
      label.append(box, " " + s.name);
      row.append(label);
      if (settings.session_sources.includes(s.id)) row.append(sessionControls(s));
      return row;
    }),
  );
}
$("settingsOpen").onclick = () => {
  if (!settings) return;
  editing = settings.sources.map((s) => ({ ...s }));
  listSources();
  $("settingsMsg").textContent = "";
  $("settings").showModal();
};
$("close").onclick = () => $("settings").close();
$("settingsForm").onsubmit = async (e) => {
  e.preventDefault();
  try {
    settings = await (await post("settings", { sources: editing })).json();
    $("settings").close();
    notify("Настройки сохранены.");
    if (activeQuery) search();
  } catch (error) {
    $("settingsMsg").textContent = error.message;
  }
};
fetch("/api/settings")
  .then((r) => r.json())
  .then((data) => (settings = data))
  .catch(() => notify("Не удалось загрузить настройки. Обновите страницу."));
