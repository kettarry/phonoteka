import json
import tempfile
import threading
import unittest
from http.client import HTTPConnection
from pathlib import Path
from unittest.mock import patch
from media.jackett import JackettError
from media.server import Application, Handler, ThreadingHTTPServer
from media.settings import Settings
from media.torrent import validate

TORRENT = b"d4:infod6:lengthi1e4:name1:x12:piece lengthi1e6:pieces20:01234567890123456789ee"

class Fixture:
    kinds = {"audiobook"}
    def __init__(self):
        self.payload = TORRENT
    def search(self, query, readers, *, kind="audiobook"):
        return [dict(id="abc", title="Тест", readers=["Актёр"], torrent="sensitive-source-token")], []
    def download(self, token):
        assert token == "sensitive-source-token"
        return self.payload

class ServerTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.directory = Path(tmp.name)
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.app = Application(self.directory)
        self.fixture = Fixture()
        self.app.public_sources["librivox"] = self.fixture
        self.server.app = self.app
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)

    def call(self, path, body=None, headers=None):
        conn = HTTPConnection("127.0.0.1", self.server.server_port)
        hdr = {"X-Media-Search": "1"}
        hdr.update(headers or {})
        conn.request("GET" if body is None else "POST", path,
                     None if body is None else json.dumps(body).encode(), hdr)
        response = conn.getresponse()
        data = response.read()
        conn.close()
        return response.status, data

    def test_previous_settings_only_show_supported_sources(self):
        old = {"base": "http://127.0.0.1:9117", "key": "private-example", "sources": [
            dict(id="rutracker", name="RuTracker", enabled=True),
            dict(id="librivox", name="LibriVox", enabled=False),
            dict(id="kinozal", name="Kinozal", enabled=False),
            dict(id="custom", name="Другой", enabled=True),
            dict(id="rutor", name="RuTor", enabled=True),
        ]}
        self.app.settings.path.write_text(json.dumps(old))
        self.app.settings = Settings(self.directory)
        cfg = json.loads(self.call("/api/settings")[1])
        self.assertEqual(cfg, {"sources": [old["sources"][1], old["sources"][4]]})
        self.assertEqual(set(self.app.sources()), {"rutor"})
        failed = self.app.search({"source": "rutracker", "query": "Книга"})
        self.assertTrue(failed["failed"])
        self.assertNotIn("Jackett", str(failed))
        self.assertNotIn("manual_url", failed)
        self.assertEqual(self.call("/api/settings", cfg)[0], 200)
        self.assertEqual(json.loads(self.app.settings.path.read_text()), cfg)

    def test_only_new_profiles_enable_sources_by_default(self):
        self.assertEqual(set(self.app.sources()), {"librivox", "rutor"})
        for previous in ([], [dict(id="kinozal", name="Kinozal", enabled=True)]):
            self.app.settings.path.write_text(json.dumps({"sources": previous}))
            self.app.settings = Settings(self.directory)
            self.assertEqual(self.app.sources(), {})

    def test_settings_and_local_access(self):
        _, data = self.call("/api/settings")
        cfg = json.loads(data)
        self.assertEqual([s["id"] for s in cfg["sources"]], ["librivox", "rutor"])
        cfg["sources"][0]["enabled"] = False
        self.assertEqual(self.call("/api/settings", cfg, {"Origin":"https://elsewhere.test"})[0], 403)
        self.assertEqual(self.call("/api/settings", cfg, {"X-Media-Search":""})[0], 403)
        self.assertEqual(self.call("/", headers={"Host":"elsewhere.test"})[0], 403)
        status, data = self.call("/api/settings", cfg)
        self.assertEqual(status, 200)
        self.assertEqual(Settings(self.directory).snapshot(), cfg)
        self.assertEqual(self.app.settings.path.stat().st_mode & 0o777, 0o600)
        cfg["sources"].append(dict(id="test-tracker", name="Тест", enabled=True))
        self.assertEqual(self.call("/api/settings", cfg)[0], 400)

    def test_search_download_retry(self):
        body = dict(query="Тест", readers=[], source="librivox")
        def search():
            return json.loads(self.call("/api/search", body)[1])
        first = search()
        record = first["items"][0]
        self.assertEqual(self.call("/api/download", {"id":record["download"]}), (200,TORRENT))
        self.assertNotIn(b"sensitive-source-token", self.app.library.database.read_bytes())
        self.fixture.payload = b"<html>login</html>"
        status, response = self.call("/api/download", {"id":record["download"]})
        self.assertEqual(status, 422)
        self.assertIn("страницу сайта", json.loads(response)["error"])
        self.assertNotIn("Jackett", json.loads(response)["error"])
        with patch.object(self.fixture, "download", side_effect=JackettError("Источник предлагает только magnet-ссылку.")):
            response = self.call("/api/download", {"id":record["download"]})[1]
            self.assertIn("magnet", json.loads(response)["error"])
        with patch.object(self.fixture, "search", side_effect=OSError("sensitive-example")):
            failed = search()
            self.assertTrue(failed["failed"])
            self.assertTrue(failed["items"][0]["cached"])
            self.assertNotIn("sensitive-example", str(failed))
        self.assertFalse(search()["failed"])
        cfg = self.app.settings.snapshot()
        cfg["sources"][0]["enabled"] = False
        self.app.settings.update(cfg)
        self.assertEqual(self.call("/api/download", {"id":record["download"]})[0],422)

class TorrentTests(unittest.TestCase):
    def test_corrupt_content(self):
        validate(TORRENT)
        for data in [b"oops", TORRENT[:-1], TORRENT+b"x", TORRENT.replace(b"i1e",b"i0e"), b"d4:infodee"]:
            with self.subTest(data=data), self.assertRaises(ValueError):
                validate(data)
