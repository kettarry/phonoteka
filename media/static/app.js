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
async function post(path, body) {
  const response = await fetch("/api/" + path, {
    method: "POST",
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
function record(item, source) {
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
  if (item.download) {
    const b = button("Скачать .torrent", () => download(item, b), "dl");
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
    rows = [];
  let pending = false;
  for (const [id, state] of searches) {
    const messages = state.pending ? ["Идёт поиск…"] : state.notes;
    if (messages.length) {
      const row = el(
        "div",
        state.name + " · " + messages.join(" "),
        "sourcestatus",
      );
      if (!state.pending) {
        if (state.manual_url) {
          const link = el("a", "Искать на сайте RuTracker ↗");
          link.href = state.manual_url;
          link.target = "_blank";
          link.rel = "noreferrer";
          row.append(" ", link);
        }
        row.append(button("Повторить", () => runSource(id, sequence)));
      }
      statuses.push(row);
    }
    pending ||= state.pending;
    for (const item of state.items) rows.push([item, state.name]);
  }
  rows.sort(
    ([a], [b]) =>
      Number(b.state === "live") - Number(a.state === "live") ||
      Number(a.cached) - Number(b.cached),
  );
  $("sourcesStatus").replaceChildren(...statuses);
  $("results").replaceChildren(
    ...rows.map(([item, name]) => record(item, name)),
  );
  $("count").textContent = "Найдено: " + rows.length;
  $("empty").hidden = rows.length > 0;
  $("empty").textContent = pending
    ? "Ожидаем ответы источников…"
    : searches.size
      ? "По этому запросу результатов пока нет."
      : "Включите хотя бы один источник в настройках.";
}
async function runSource(id, current) {
  const state = searches.get(id);
  state.pending = true;
  draw();
  try {
    const data = await (
      await post("search", { ...activeQuery, source: id })
    ).json();
    if (sequence !== current) return;
    Object.assign(state, { manual_url: "" }, data);
  } catch (e) {
    if (sequence === current) state.notes = [e.message];
  } finally {
    if (sequence === current) {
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
      if (!["librivox", "rutor", "rutracker", "kinozal"].includes(s.id))
        row.append(
          button("Удалить", () => {
            editing = editing.filter((x) => x !== s);
            listSources();
          }),
        );
      return row;
    }),
  );
}
$("settingsOpen").onclick = () => {
  if (!settings) return;
  editing = settings.sources.map((s) => ({ ...s }));
  listSources();
  $("base").value = settings.base;
  $("dashboard").href = settings.base;
  $("key").value = "";
  $("key").placeholder = settings.has_key
    ? "Ключ сохранён"
    : "Из панели Jackett";
  $("settingsMsg").textContent = "";
  $("settings").showModal();
};
$("close").onclick = () => $("settings").close();
$("addSource").onclick = () => {
  const id = $("newID").value.trim(),
    name = $("newName").value.trim() || id;
  if (
    !/^[a-z0-9][a-z0-9-]{0,63}$/.test(id) ||
    editing.some((s) => s.id === id)
  ) {
    $("settingsMsg").textContent = "Укажите новый ID индексатора из Jackett.";
    return;
  }
  editing.push({ id, name, enabled: true });
  $("newID").value = "";
  $("newName").value = "";
  $("settingsMsg").textContent = "";
  listSources();
};
$("settingsForm").onsubmit = async (e) => {
  e.preventDefault();
  try {
    settings = await (
      await post("settings", {
        base: $("base").value,
        key: $("key").value,
        sources: editing,
      })
    ).json();
    $("key").value = "";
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
