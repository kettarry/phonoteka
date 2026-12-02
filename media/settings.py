"""Preferences for the search sources available in this app."""
import json
import os
import tempfile
from pathlib import Path
from threading import RLock


SOURCES = {"librivox": "LibriVox", "rutor": "RuTor"}


class Settings:
    def __init__(self, directory):
        self.path = Path(directory) / "settings.json"
        self.path.parent.mkdir(parents=True, mode=0o700, exist_ok=True)
        self.lock = RLock()
        if self.path.exists():
            # Older installations may contain indexers that no longer have an adapter.
            self.data = self.normalize(json.loads(self.path.read_text()), loading=True)
        else:
            self.data = {"sources": [dict(id=code, name=name, enabled=True)
                                     for code, name in SOURCES.items()]}

    @staticmethod
    def normalize(values, *, loading=False):
        sources = values.get("sources")
        if not isinstance(sources, list):
            raise ValueError("Проверьте список источников.")
        enabled = {}
        for source in sources:
            code = source["id"]
            if loading and code not in SOURCES:
                continue
            if code not in SOURCES or code in enabled or type(source["enabled"]) is not bool:
                raise ValueError("Проверьте выбранные источники.")
            enabled[code] = source["enabled"]
        if not loading and enabled.keys() != SOURCES.keys():
            raise ValueError("Передайте настройки всех доступных источников.")
        return {"sources": [dict(id=code, name=name, enabled=enabled.get(code, False))
                            for code, name in SOURCES.items()]}

    def update(self, values):
        with self.lock:
            data = self.normalize(values)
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
