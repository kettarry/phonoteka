import tempfile
import time
import unittest
from pathlib import Path
from media.search import Library, seed_status

class Source:
    kinds = {"audiobook"}
    def __init__(self):
        self.items = [
            dict(id="1", title="Книга", author="Антон", readers=["Пётр Иванов", "Олег Смирнов"], torrent="one"),
            dict(id="2", title="Книга", author="Пётр Иванов", readers=["Олег Смирнов"], torrent="two"),
        ]
    def search(self, query, readers, *, kind="audiobook"):
        self.last_kind = kind
        return self.items, []
    def download(self, token):
        return token.encode()

class SearchTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.lib = Library(Path(tmp.name))
        self.src = Source()

    def find(self, readers=(), mode="all", query="", kind="audiobook"):
        return self.lib.search("test", self.src, kind, query, list(readers), mode)

    def test_cast_and_cache(self):
        result = self.find(["Иванов Петр", "смирнов олег"])
        self.assertEqual(len(result["items"]), 1)
        self.assertEqual(len(result["items"][0]["matched"]), 2)
        self.assertNotIn("torrent", result["items"][0])
        self.assertEqual(len(self.find(["Иванов Петр", "смирнов олег"], "any")["items"]), 2)
        self.src.items = []
        self.assertEqual(len(self.find(["Пётр Иванов"])["items"]), 1)

    def test_other_media_type(self):
        self.assertFalse(self.find(kind="movie")["items"])
        self.src.kinds = {"movie", "audiobook"}
        self.src.items = [dict(id="f", title="Фильм", details={"year": 2005})]
        item = self.find(query="Фильм", kind="movie")["items"][0]
        self.assertEqual(self.src.last_kind, "movie")
        self.assertEqual((item["kind"], item["title"], item["details"]), ("movie", "Фильм", {"year": 2005}))

    def test_legacy_librivox_zip_label(self):
        with self.lib.connect() as db:
            db.execute("INSERT INTO items VALUES(?,?,?,?,?)", ("librivox", "audiobook", "old",
                       '{"title":"Книга","size":12345,"readers":["Олег"]}', time.time()))
        self.src.items = []
        rows = self.lib.search("librivox", self.src, "audiobook", "", ["Олег"], "all")["items"]
        self.assertEqual(rows[0]["size_label"], "ZIP")

    def test_seeds(self):
        self.assertEqual(seed_status(3, None, 2000)[0], "unknown-age")
        self.assertEqual(seed_status(3, 100, 2000)[0], "old")
        self.assertEqual(seed_status(0, 1999, 2000)[0], "zero")
        self.assertEqual(seed_status(None, None, 2000)[0], "unknown")
        self.assertEqual(seed_status(3, 1999, 2000)[0], "live")
