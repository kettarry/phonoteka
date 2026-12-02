import json
import unittest
from unittest.mock import patch
from urllib.parse import parse_qs, urlsplit

from media.librivox import LibriVox


BOOK = "https://librivox.org/russian-book/"
ZIP = "https://archive.org/compress/test/formats=64KBPS MP3&file=/test.zip"
TORRENT = "https://www.archive.org/download/test/test_archive.torrent"
CARD = f"""
<h1>Детство</h1>
<p class="book-page-author"><a>Leo Tolstoy <span>(1828 - 1910)</span></a></p>
<p class="book-page-genre"><span>Language:</span> Russian</p>
<dl><dt>Read by:</dt><dd><a href="https://librivox.org/reader/2">Иван Иванов</a></dd>
<dt>Meta Coordinator:</dt><dd><a href="https://librivox.org/reader/3">Редактор</a></dd>
<dt>Download torrent</dt><dd><a href="{TORRENT}">Torrent</a></dd>
<dt>Running Time:</dt><dd>3:30:37</dd><dt>Zip file size:</dt><dd>97 MB</dd>
<dt>Whole book (zip file)</dt><dd><a href="{ZIP}">Download</a></dd></dl>
<table><tr><td><a href="https://librivox.org/reader/295">Yakovlev Valery</a></td></tr></table>
"""


def listing(url=BOOK, language="Russian", pagination=""):
    return json.dumps({"status": "SUCCESS", "pagination": pagination,
                       "results": f'<li><a href="{url}" class="book-cover"></a>'
                                  f'<p class="book-meta">Complete | Solo | {language}</p></li>'}).encode()


def empty():
    return b'{"status":"SUCCESS","results":"No results found","pagination":""}'


class LibriVoxTests(unittest.TestCase):
    def setUp(self):
        self.api = LibriVox()

    @patch("media.librivox._read")
    def test_title_and_multiple_performers_without_cache(self, read):
        def answer(url, domain, limit):
            if url == BOOK:
                return CARD.encode()
            return listing() if parse_qs(urlsplit(url).query).get("reader") == ["yakovlev"] else empty()
        read.side_effect = answer
        books, warnings = self.api.search("", ["Валерий Яковлев"])
        self.assertEqual(warnings, [])
        book, = books
        self.assertEqual(book["author"], "Leo Tolstoy")
        self.assertCountEqual(book["readers"], ["Иван Иванов", "Yakovlev Valery"])
        self.assertEqual(book["reader_aliases"]["Yakovlev Valery"], ["Валерий Яковлев"])
        self.assertEqual(book["torrent"], TORRENT)
        self.assertEqual(book["direct"], ZIP.replace(" ", "%20"))
        self.assertEqual(book["size"], 97 * 1024 ** 2)
        self.assertEqual(book["size_label"], "ZIP")
        self.assertIsNone(book["seeds"])

    @patch("media.librivox._read")
    def test_query_matches_author_or_title_and_filters_language(self, read):
        def answer(url, domain, limit):
            if url == BOOK:
                return CARD.replace("Russian</p>", "Multilingual</p>").encode()
            if parse_qs(urlsplit(url).query).get("author"):
                return listing()
            return listing(language="English")
        read.side_effect = answer
        books, warnings = self.api.search("Толстой", [])
        self.assertEqual(books, [])
        self.assertIn("Русский язык записи не подтверждён", warnings[0])

    @patch("media.librivox._read")
    def test_empty_vs_unavailable(self, read):
        read.return_value = empty()
        self.assertEqual(self.api.search("редкая книга", []), ([], []))
        read.side_effect = OSError("down")
        with self.assertRaisesRegex(ValueError, "временно недоступен"):
            self.api.search("редкая книга", [])

    @patch("media.librivox._read")
    def test_duplicate_cards_and_partial_failure(self, read):
        def answer(url, domain, limit):
            if url == BOOK:
                return CARD.encode()
            if parse_qs(urlsplit(url).query).get("author"):
                raise OSError("retry")
            if "search_page=2" in url:
                return listing()
            return listing(pagination='<a data-page_number="2">2</a>')
        read.side_effect = answer
        books, warnings = self.api.search("Детство", [])
        self.assertEqual(len(books), 1)
        self.assertIn("Часть запросов", warnings[0])
        self.assertEqual(len([c for c in read.call_args_list if c.args[0] == BOOK]), 1)

    @patch("media.librivox._book")
    @patch("media.librivox._catalog_search")
    def test_prolific_reader_does_not_crowd_out_another(self, catalog, book):
        first = [f"first-{n}" for n in range(45)]
        catalog.side_effect = lambda field, term: (first if term == "first" else ["rare"], 0, False)
        book.side_effect = lambda url, readers: {"id": url}
        result, warnings = self.api.search("", ["First", "Second"])
        self.assertIn({"id": "rare"}, result)
        self.assertEqual(len(result), 30)
        self.assertTrue(warnings)

    @patch("media.librivox._read")
    def test_archive_download_is_scoped(self, read):
        read.return_value = b"torrent"
        self.assertEqual(self.api.download(TORRENT), b"torrent")
        for bad in ["https://archive.org.example/test.torrent", "https://user@archive.org/test.torrent",
                    "https://archive.org:9000/test.torrent", "https://archive.org/book.zip"]:
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                self.api.download(bad)
        self.assertEqual(read.call_count, 1)
