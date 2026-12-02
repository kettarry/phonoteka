"""Local recording index and presentation of source results."""
from contextlib import closing, contextmanager
import hashlib
import json
import re
import sqlite3
import time
from pathlib import Path
from threading import RLock
from urllib.parse import urlsplit


def words(value):
    return re.findall(r"[^\W_]+", value.casefold().replace("ё", "е"))


def reader_key(value):
    return tuple(sorted(words(value)))


def matched_readers(item, requested):
    matches = set()
    for reader in item.get("readers", []):
        variants = [reader, *item.get("reader_aliases", {}).get(reader, [])]
        for index, name in enumerate(requested):
            key = reader_key(name)
            if key and any(set(key) <= set(reader_key(variant)) for variant in variants):
                matches.add((index, reader))
    return matches


def seed_status(seeds, observed, now):
    if seeds is None:
        return "unknown", "Нет данных о сидах"
    if observed is None or observed > now:
        return "unknown-age", f"Сидов: {seeds} · давность неизвестна"
    minutes = int((now - observed) / 60)
    age = f"{minutes} мин назад" if minutes < 60 else f"{minutes // 60} ч назад"
    state = "old" if minutes >= 30 else ("live" if seeds else "zero")
    return state, f"Сидов: {seeds} · {age}"


def archive_link(url):
    try:
        parts = urlsplit(url or "")
        if parts.scheme == "https" and (parts.hostname == "archive.org" or
                (parts.hostname or "").endswith(".archive.org")) and not parts.username and not parts.password:
            return url
    except ValueError:
        pass
    return ""


class Library:
    def __init__(self, directory):
        directory = Path(directory)
        directory.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.database = directory / "index.sqlite"
        self.actions = {}
        self.lock = RLock()
        with self.connect() as db:
            db.execute("CREATE TABLE IF NOT EXISTS items (source TEXT, kind TEXT, id TEXT, body TEXT, updated REAL, PRIMARY KEY(source,kind,id))")

    @contextmanager
    def connect(self):
        with closing(sqlite3.connect(self.database, timeout=10)) as db:
            with db:
                yield db

    def search(self, source, adapter, kind, query, readers, mode):
        if kind not in adapter.kinds:
            return {"items": [], "notes": []}
        failed = False
        try:
            fresh, notes = adapter.search(query, readers, kind=kind)
        except (ValueError, OSError, RuntimeError) as error:
            # Adapters may get exceptions containing a private download URL.
            public = getattr(error, "public_message", "")
            fresh, notes, failed = [], [public or "Источник не ответил. Проверьте подключение и повторите поиск."], True
        now = time.time()
        found = {}
        with self.connect() as db:
            if readers or failed:
                rows = db.execute("SELECT id,body FROM items WHERE source=? AND kind=? ORDER BY updated DESC", (source, kind))
                for identity, body in rows:
                    item = json.loads(body)
                    tokens = set(words(item["title"] + " " + item.get("author", "")))
                    if query and not set(words(query)) <= tokens:
                        continue
                    found[identity] = (item, True)
            for original in fresh:
                item = dict(original)
                identity = str(item["id"])
                token = item.pop("torrent", "")
                item["has_torrent"] = bool(token)
                item["direct"] = archive_link(item.get("direct"))
                found[identity] = (item, False)
                # Store only display metadata. Source download tokens can contain credentials.
                saved = {k: item[k] for k in ("title", "author", "readers", "reader_aliases", "size", "size_label",
                         "duration", "seeds", "observed", "has_torrent", "direct", "details") if k in item}
                db.execute("INSERT OR REPLACE INTO items VALUES(?,?,?,?,?)",
                           (source, kind, identity, json.dumps(saved, ensure_ascii=False), now))
                if token:
                    with self.lock:
                        self.actions[self.handle(source, kind, identity)] = (source, kind, identity, item["title"], token)
            db.execute("DELETE FROM items WHERE updated < ?", (now - 90 * 86400,))
        result = []
        for identity, (item, cached) in found.items():
            matches = matched_readers(item, readers)
            count = len({i for i, _ in matches})
            if readers and (count == 0 or mode == "all" and count != len(readers)):
                continue
            handle = self.handle(source, kind, identity)
            if item.get("has_torrent"):
                with self.lock:
                    self.actions.setdefault(handle, (source, kind, identity, item["title"], ""))
            state, status = seed_status(item.get("seeds"), item.get("observed"), now)
            result.append(dict(kind=kind, details=item.get("details", {}), title=item["title"], author=item.get("author", ""),
                               readers=item.get("readers", []), matched=sorted({n for _, n in matches}),
                               size=item.get("size"), size_label=item.get("size_label", "ZIP" if source == "librivox" else ""), duration=item.get("duration", ""),
                               download=handle if item.get("has_torrent") else "", direct=item.get("direct", ""),
                               state=state, status=status, seeds=item.get("seeds"), cached=cached))
        return {"items": result, "notes": notes, "failed": failed}

    @staticmethod
    def handle(source, kind, identity):
        return hashlib.sha256(("\x00".join((source, kind, identity))).encode()).hexdigest()

    def download(self, handle, adapters):
        with self.lock:
            action = self.actions.get(handle)
        if not action or action[0] not in adapters:
            raise ValueError("Раздача недоступна. Повторите поиск.")
        source, kind, identity, title, token = action
        adapter = adapters[source]
        if not token:
            items, _ = adapter.search(title, [], kind=kind)
            token = next((i.get("torrent") for i in items if str(i["id"]) == identity), "")
        if not token:
            raise ValueError("Ссылка устарела. Повторите поиск.")
        return title, adapter.download(token)
