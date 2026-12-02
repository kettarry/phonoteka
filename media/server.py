import argparse
import json
import os
import re
import sys
import webbrowser
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import quote, urlencode, urlsplit

from .jackett import Jackett, JackettError, RuTor
from .librivox import LibriVox
from .search import Library
from .settings import Settings
from .torrent import MetainfoError, validate

STATIC = Path(__file__).with_name("static")
ASSETS = {"/": ("index.html", "text/html; charset=utf-8"),
          "/app.js": ("app.js", "text/javascript; charset=utf-8"),
          "/style.css": ("style.css", "text/css; charset=utf-8")}


class Application:
    def __init__(self, directory):
        self.settings = Settings(directory)
        self.library = Library(directory)
        self.public_sources = {"librivox": LibriVox(), "rutor": RuTor()}

    def sources(self):
        cfg = self.settings.snapshot()
        adapters = {}
        for source in cfg["sources"]:
            if not source["enabled"]:
                continue
            code = source["id"]
            if code in self.public_sources:
                adapters[code] = self.public_sources[code]
            elif cfg["key"]:
                adapters[code] = Jackett(code, cfg["base"], cfg["key"])
        return adapters

    def search(self, body):
        query = body.get("query", "")
        readers = body.get("readers", [])
        mode = body.get("mode", "all")
        if (not isinstance(query, str) or len(query) > 256 or not isinstance(readers, list)
                or len(readers) > 12 or not all(isinstance(s, str) and 0 < len(s.strip()) <= 96 for s in readers)
                or mode not in ("all", "any") or not (query.strip() or readers)):
            raise ValueError("Введите название, автора или имя чтеца.")
        source = body.get("source")
        adapter = self.sources().get(source)
        if adapter:
            result = self.library.search(source, adapter, "audiobook", query.strip(), readers, mode)
        else:
            result = {"items": [], "notes": ["Подключите трекер в Jackett и сохраните API-ключ в настройках."], "failed": True}
        if source == "rutracker" and result.get("failed"):
            term = query.strip() or " ".join(readers)
            try:
                search = "?" + urlencode({"nm": term}, encoding="cp1251")
            except UnicodeEncodeError:
                search = ""
            result["manual_url"] = "https://rutracker.org/forum/tracker.php" + search
        return result


class Handler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass

    def response(self, status, data, mime, filename=None):
        self.send_response(status)
        self.send_header("Content-Type", mime)
        self.send_header("Content-Length", str(len(data)))
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("Cache-Control", "no-store")
        self.send_header("Referrer-Policy", "no-referrer")
        self.send_header("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'")
        if filename:
            self.send_header("Content-Disposition", "attachment; filename=book.torrent; filename*=UTF-8''" + quote(filename, safe=""))
        self.end_headers()
        try:
            self.wfile.write(data)
        except (BrokenPipeError, ConnectionResetError):
            pass

    def reply(self, body, status=200):
        self.response(status, json.dumps(body, ensure_ascii=False).encode(), "application/json; charset=utf-8")

    def local(self):
        return self.headers.get("Host") in (f"127.0.0.1:{self.server.server_port}", f"localhost:{self.server.server_port}")

    def do_GET(self):
        if not self.local():
            return self.reply({"error": "Недопустимый адрес."}, 403)
        path = urlsplit(self.path).path
        if path in ASSETS:
            name, mime = ASSETS[path]
            return self.response(200, (STATIC / name).read_bytes(), mime)
        if path == "/api/settings":
            return self.reply(self.server.app.settings.public())
        return self.reply({"error": "Страница не найдена."}, 404)

    def do_POST(self):
        origin = self.headers.get("Origin")
        if (not self.local() or self.headers.get("X-Media-Search") != "1" or
                (origin and origin != "http://" + self.headers["Host"])):
            return self.reply({"error": "Откройте локальное приложение."}, 403)
        path = urlsplit(self.path).path
        try:
            length = int(self.headers.get("Content-Length", "0"))
            if not 0 < length <= 32768:
                raise ValueError
            body = json.loads(self.rfile.read(length))
            if not isinstance(body, dict):
                raise ValueError
        except (ValueError, UnicodeError):
            return self.reply({"error": "Проверьте данные запроса."}, 400)
        app = self.server.app
        try:
            if path == "/api/search":
                return self.reply(app.search(body))
            if path == "/api/settings":
                app.settings.update(body)
                return self.reply(app.settings.public())
            if path == "/api/download":
                title, data = app.library.download(body["id"], app.sources())
                validate(data)
                title = re.sub(r'[^\w .()-]+', "_", title).strip(" .")[:96] or "Аудиокнига"
                return self.response(200, data, "application/x-bittorrent", title + ".torrent")
        except (MetainfoError, JackettError) as error:
            return self.reply({"error": str(error)}, 422)
        except (ValueError, OSError, RuntimeError, TypeError, KeyError, AttributeError) as error:
            if path == "/api/download":
                return self.reply({"error": "Не удалось получить корректный .torrent. Проверьте подключение к источнику и повторите поиск."}, 422)
            if path == "/api/settings":
                return self.reply({"error": "Не удалось сохранить настройки. Проверьте локальный адрес с портом и уникальные ID источников."}, 400)
            return self.reply({"error": "Не удалось выполнить поиск. Попробуйте ещё раз."}, 503)
        return self.reply({"error": "Страница не найдена."}, 404)


def main():
    parser = argparse.ArgumentParser(description="Локальный поиск аудиокниг")
    parser.add_argument("--port", type=int, default=8768)
    parser.add_argument("--no-browser", action="store_true")
    parser.add_argument("--data-dir", type=Path, default=Path.home() / "Library/Application Support/Media Search")
    args = parser.parse_args()
    os.umask(0o077)
    try:
        app = Application(args.data_dir)
        server = ThreadingHTTPServer(("127.0.0.1", args.port), Handler)
    except (OSError, ValueError) as error:
        sys.exit("Не удалось запустить приложение. Проверьте файл настроек и свободен ли порт. " + type(error).__name__)
    server.app = app
    address = f"http://127.0.0.1:{server.server_port}"
    print(f"Поиск аудиокниг: {address}", flush=True)
    if not args.no_browser:
        webbrowser.open(address)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == "__main__":
    main()
