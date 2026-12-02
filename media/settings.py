"""Local source preferences. Secrets never appear in the public view."""
import json
import os
import re
import tempfile
from pathlib import Path
from threading import RLock
from urllib.parse import urlsplit


DEFAULTS = [
    dict(id="librivox", name="LibriVox", enabled=True),
    dict(id="rutracker", name="RuTracker", enabled=True),
    dict(id="kinozal", name="Kinozal", enabled=True),
    dict(id="rutor", name="RuTor", enabled=True),
]


class Settings:
    def __init__(self, directory):
        self.path = Path(directory) / "settings.json"
        self.path.parent.mkdir(parents=True, mode=0o700, exist_ok=True)
        self.lock = RLock()
        self.data = {"base": "http://127.0.0.1:9117", "key": "", "sources": [s.copy() for s in DEFAULTS]}
        if self.path.exists():
            self.data = self.validate(json.loads(self.path.read_text()), "")

    @staticmethod
    def validate(values, previous_key):
        base = values.get("base", "").strip().rstrip("/")
        url = urlsplit(base)
        if (url.scheme not in ("http", "https") or url.hostname not in ("127.0.0.1", "localhost", "::1")
                or url.username or url.password or url.query or url.fragment or not url.port):
            raise ValueError("Укажите локальный адрес Jackett с портом.")
        key = values.get("key", "") or previous_key
        if not isinstance(key, str) or len(key) > 256 or any(c.isspace() for c in key):
            raise ValueError("Проверьте API-ключ Jackett.")
        sources = values.get("sources")
        if not isinstance(sources, list) or len(sources) > 32:
            raise ValueError("Можно подключить до 32 источников.")
        clean = []
        seen = set()
        for source in sources:
            code = source["id"]
            name = source["name"].strip()
            if (not re.fullmatch(r"[a-z0-9][a-z0-9-]{0,63}", code) or code in seen or
                    code in ("all", "filter") or not 1 <= len(name) <= 64 or type(source["enabled"]) is not bool):
                raise ValueError("Проверьте название и уникальный ID источника.")
            seen.add(code)
            clean.append(dict(id=code, name=name, enabled=source["enabled"]))
        return dict(base=base, key=key, sources=clean)

    def update(self, values):
        with self.lock:
            data = self.validate(values, self.data["key"])
            with tempfile.NamedTemporaryFile(mode="w", dir=self.path.parent, delete=False) as f:
                try:
                    json.dump(data, f, ensure_ascii=False)
                    f.flush()
                    os.fsync(f.fileno())
                    os.replace(f.name, self.path)
                finally:
                    Path(f.name).unlink(missing_ok=True)
            self.data = data

    def snapshot(self):
        with self.lock:
            return dict(self.data, sources=[s.copy() for s in self.data["sources"]])

    def public(self):
        data = self.snapshot()
        data["has_key"] = bool(data.pop("key"))
        return data
