import unittest
from email.message import Message
from urllib.parse import parse_qs, urlsplit
from unittest.mock import patch
from xml.etree import ElementTree as ET

from media.jackett import Jackett, JackettError

BASE = "http://127.0.0.1:9117"
NS = "{http://torznab.com/schemas/2015/feed}"


def item(source, title, *, language=None, guid="123", seeds=None, desc="", category="3030", magnet=False):
    elem = ET.Element("item")
    ET.SubElement(elem, "title").text = title
    ET.SubElement(elem, "guid").text = guid
    ET.SubElement(elem, "description").text = desc
    ET.SubElement(elem, "category").text = category
    if language:
        ET.SubElement(elem, "language").text = language
    if seeds is not None:
        ET.SubElement(elem, NS + "attr", name="seeders", value=str(seeds))
    ET.SubElement(elem, "enclosure", length="1024",
                  url="magnet:?xt=abc" if magnet else f"{BASE}/dl/{source}/?jackett_apikey=fake&path=abc_123")
    return elem


def rss(*items):
    root = ET.Element("rss")
    ET.SubElement(root, "channel").extend(items)
    return ET.tostring(root, encoding="utf-8")


class JackettTests(unittest.TestCase):
    def search(self, source, items, *, page="", query="книга", readers=()):
        adapter = Jackett(source, BASE, "example")
        headers = Message()
        headers["Date"] = "Tue, 01 Dec 2026 10:00:00 GMT"
        headers["Content-Type"] = "text/html; charset=windows-1251"
        with patch("media.jackett._get", side_effect=lambda url, *args, **kw:
                   (rss(*items), headers) if kw["local"] else (page.encode("cp1251"), headers)):
            return adapter.search(query, readers)

    def test_kinozal_card_supplies_language_multiple_readers_and_seeds(self):
        title = item("kinozal", "Антология - RUSSIAN", guid="https://kinozal.me/details.php?id=412", seeds=17)
        page = "<div><b>Язык:</b> Русский<br><b>Озвучивают:</b> Пётр Иванов, Иван Петров<br>Сиды: 0<br>Продолжительность: 03:12:26</div>"
        rows, notes = self.search("kinozal", [title], page=page)
        self.assertEqual(len(rows), 1)
        self.assertFalse(notes)
        self.assertEqual(rows[0]["readers"], ["Пётр Иванов", "Иван Петров"])
        self.assertEqual(rows[0]["duration"], "03:12:26")
        self.assertEqual(rows[0]["seeds"], 0)
        self.assertIsNotNone(rows[0]["observed"])
        self.assertEqual(rows[0]["torrent"], "abc_123")
        self.assertNotIn("jackett_apikey", repr(rows))

    def test_kinozal_generated_language_and_cyrillic_are_insufficient(self):
        rows, notes = self.search("kinozal", [item("kinozal", "Книга - RUSSIAN")])
        self.assertEqual(rows, [])
        self.assertTrue(any("озвучки" in note for note in notes))

    def test_rutracker_ambiguous_zero_and_wrong_language(self):
        rus = item("rutracker", "Книга [RUS]", guid="https://rutracker.org/forum/viewtopic.php?t=17", seeds=0)
        foreign = item("rutracker", "Книга [RUS]", guid="other", language="English")
        rows, _ = self.search("rutracker", [rus, foreign],
                              page='<div class="post_body"><b>Исполнитель:</b> Иван Иванов<br>Автор: Лев Толстой</div>')
        self.assertEqual(len(rows), 1)
        self.assertIsNone(rows[0]["seeds"])
        self.assertIsNone(rows[0]["observed"])
        self.assertEqual(rows[0]["author"], "Лев Толстой")

    def test_rutor_mixed_feed_needs_kind_and_language(self):
        book = item("rutor", "Фальшивые зеркала (1999) MP3", category="8000",
                    guid="https://rutor.info/torrent/26764/falshivye-zerkala", seeds=3)
        movie = item("rutor", "Фильм [RUS]", category="8000", guid="456")
        page = "<div><b>Исполнитель:</b> Вячеслав Герасимов, Ирина Ерисанова<br>Язык: Русский<br>Тип: Аудиокнига</div>"
        rows, _ = self.search("rutor", [book, movie], page=page)
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["readers"], ["Вячеслав Герасимов", "Ирина Ерисанова"])
        self.assertEqual(rows[0]["seeds"], 3)
        self.assertIsNotNone(rows[0]["observed"])

    def test_rutor_publisher_identifies_spoken_language_of_this_edition(self):
        release = item("rutor", "Автор - Лунный кот и ларец (2006) FLAC", category="8000",
                       guid="https://rutor.is/torrent/15/")
        card = "<b>Тип :</b> Аудиокнига<br>Исполнитель: Иван Иванов<br>"
        announcement = ('Описание: Издательский дом "Пример" представляет в серии аудиокниг '
                        'аудиоверсию книги А. Автора «Лунный кот и ларец». Теперь Лунный кот говорит по-русски!')
        for body, expected in [
            (card + announcement, 1),
            (card + announcement.replace("Лунный кот и ларец", "Другое произведение"), 0),
            (card + "Описание: В финале Лунный кот говорит по-русски.", 0),
            (card + announcement + "<br>Язык озвучки: немецкий", 0),
            (card + "<fieldset><legend>Связанные раздачи</legend>" + announcement + "</fieldset>", 0),
        ]:
            with self.subTest(body=body):
                rows, _ = self.search("rutor", [release], page=body)
                self.assertEqual(len(rows), expected)

    def test_rutor_language_description_conflicts_and_total_candidates(self):
        title = "Книга — аудиокнига"
        russian = "Аудиокнига записана на русском языке."
        for tag, text in [(" [ENG]", russian), (" [RUS/ENG]", russian),
                          ("", "Аудиокнига записана на русском языке только частично, основные главы озвучены на английском."),
                          ("", russian + "<br>Аудиокнига записана на английском языке.")]:
            with self.subTest(tag=tag, text=text):
                record = item("rutor", title + tag, category="8000", guid="https://rutor.is/torrent/15/")
                rows, notes = self.search("rutor", [record], page=text)
                self.assertFalse(rows)
                self.assertIn("Найдено кандидатов: 1.", notes)

    def test_audio_edition_year_and_unconfirmed_language_are_distinguished(self):
        release = item("rutor", "Книга (2004) MP3", category="8000",
                       guid="https://rutor.is/torrent/16/")
        page = "Год издания аудио книги: 2004<br>Формат/Кодек: mp3<br>Перевод с английского."
        rows, notes = self.search("rutor", [release], page=page)
        self.assertFalse(rows)
        self.assertTrue(any("Русский язык озвучки не подтверждён: 1" in n for n in notes))
        rows, _ = self.search("rutor", [release], page=page + "<br>Язык: русский")
        self.assertEqual(len(rows), 1)

    def test_generic_indexer_is_scoped_to_books_and_never_opens_detail_hosts(self):
        audio = item("third-site", "Книга", desc="Язык озвучки: русский<br>Читает: Анна Ёлкина",
                     guid="https://elsewhere.invalid/detail", magnet=True)
        other = item("third-site", "Фильм [RU]", category="2000")
        rows, notes = self.search("third-site", [other, audio])
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["readers"], ["Анна Ёлкина"])
        self.assertEqual(rows[0]["torrent"], "")
        self.assertTrue(any("magnet" in n for n in notes))
        adapter = Jackett("third-site", BASE, "example")
        self.assertEqual(adapter._card_url("https://elsewhere.invalid/detail"), "")

    def test_names_searched_separately_and_candidates_deduplicated(self):
        adapter = Jackett("other-site", BASE, "example")
        with patch.object(adapter, "_feed", return_value=[item("other-site", "Книга [RU]")]) as feed:
            rows, notes = adapter.search("", ["Один", "Два"])
            self.assertEqual([call.args[0] for call in feed.call_args_list], ["Один", "Два"])
            self.assertEqual(len(rows), 1)
            self.assertTrue(notes)
            feed.reset_mock()
            adapter.search("Названная книга", ["Один"])
            feed.assert_called_once_with("Названная книга")

    def test_recording_language_takes_priority_over_general_language(self):
        for description, expected in [
            ("Язык: русский<br>Язык озвучки: английский", 0),
            ("Язык: английский, Язык озвучки: русский", 1),
            ("Язык озвучки: русский<br>Язык записи: английский", 0),
            ("Язык озвучки: русский; Audio language: English", 0),
        ]:
            with self.subTest(description=description):
                rows, _ = self.search("third-site", [item("third-site", "Книга", desc=description)])
                self.assertEqual(len(rows), expected)
        candidate = item("kinozal", "Книга [RUS]",
                         guid="https://kinozal.me/details.php?id=412", desc="Язык озвучки: английский")
        rows, _ = self.search("kinozal", [candidate], page="<div>Язык озвучки: русский</div>")
        self.assertEqual(rows, [])
        ET.SubElement(candidate, NS + "attr", name="audio_language", value="русский")
        rows, _ = self.search("kinozal", [candidate], page="<div>Язык: русский</div>")
        self.assertEqual(rows, [])

    def test_reader_candidates_share_the_card_budget_and_prioritize_joint_recordings(self):
        adapter = Jackett("other-site", BASE, "example")
        a = [item("other-site", f"Первый {n} [RU]", guid=f"first-{n}") for n in range(20)]
        b = [item("other-site", f"Второй {n} [RU]", guid=f"second-{n}") for n in range(20)]
        joint = item("other-site", "Общая озвучка [RU]", guid="together")
        with patch.object(adapter, "_feed", side_effect=[a + [joint], b + [joint]]):
            rows, _ = adapter.search("", ["Первый", "Второй"])
        titles = [r["title"] for r in rows]
        self.assertEqual(titles[0], "Общая озвучка [RU]")
        self.assertIn("Второй 0 [RU]", titles)
        self.assertIn("Первый 0 [RU]", titles)
        self.assertEqual(len(titles), 16)

    def test_detail_and_download_have_fixed_destinations(self):
        adapter = Jackett("kinozal", BASE, "example")
        for url in ["https://kinozal.me.attacker.invalid/details.php?id=1",
                    "https://a@kinozal.me/details.php?id=3",
                    "https://kinozal.me:9117/details.php?id=4",
                    "http://127.0.0.1/details.php?id=150"]:
            self.assertEqual(adapter._card_url(url), "")
        self.assertEqual(adapter._card_url("https://kinozal.me/details.php?id=1&token=private"),
                         "https://kinozal.me/details.php?id=1")
        with patch("media.jackett._get", return_value=(b"torrent", {})) as get:
            self.assertEqual(adapter.download("ABCab_1"), b"torrent")
            target = urlsplit(get.call_args.args[0])
            self.assertEqual(target.netloc, "127.0.0.1:9117")
            self.assertEqual(target.path, "/dl/kinozal/")
            self.assertEqual(parse_qs(target.query)["path"], ["ABCab_1"])
            with self.assertRaises(JackettError):
                adapter.download("https://external.invalid/")
        with self.assertRaises(ValueError):
            Jackett("kinozal", "https://external.invalid", "example")

    def test_rutor_requests_fresh_counts_from_other_category(self):
        adapter = Jackett("rutor", BASE, "example")
        with patch("media.jackett._get", return_value=(rss(), {})) as get:
            adapter.search("Фальшивые зеркала", [])
        params = parse_qs(urlsplit(get.call_args.args[0]).query)
        self.assertEqual(params["cache"], ["false"])
        self.assertEqual(params["cat"], ["8000"])

    def test_torznab_error_masks_private_details(self):
        adapter = Jackett("kinozal", BASE, "example")
        with patch("media.jackett._get", return_value=(b'<error code="100" description="URL with a secret"/>', {})):
            with self.assertRaisesRegex(JackettError, "API-ключ") as caught:
                adapter.search("книга", [])
        self.assertNotIn("secret", str(caught.exception))

    def test_reader_query_recovers_partial_failure(self):
        adapter = Jackett("new", BASE, "example")
        with patch.object(adapter, "_feed", side_effect=[JackettError("Временно недоступен"), [item("new", "Озвучка [RUS]")]]):
            rows, notes = adapter.search("", ["Один", "Два"])
        self.assertEqual(len(rows), 1)
        self.assertIn("Временно недоступен", notes)


class PublicRuTorTests(unittest.TestCase):
    def test_public_search_reads_book_section_and_ignores_external_downloads(self):
        from media.jackett import RuTor

        headers = Message()
        headers["Date"] = "Tue, 01 Dec 2026 10:00:00 GMT"
        listing = """
          <table><tr><td><a href="/torrent/472/">Новости трекера</a></td></tr></table>
          <div id="index"><table>
          <tr><td><a class="downgif" href="//d.rutor.info/download/26764"></a>
          <a href="/torrent/26764/falshivye-zerkala">Фальшивые зеркала</a></td>
          <td>1.20&nbsp;GB</td><td><span class="green">3</span></td></tr>
          <tr><td><a class="downgif" href="//external.invalid/download/19"></a>
          <a href="/torrent/19/other">Другая запись</a></td></tr></table></div>"""
        page = """<table id="details"><tr><td>
          <b>Язык:</b> Русский<br><b>Тип:</b> Аудиокнига<br>
          <b>Исполнитель:</b> Ирина Ерисанова</td></tr>
          <tr><td>Раздают</td><td>2</td></tr>
          <tr><td>Сидер замечен</td><td>01-01-2024 12:00:00 (давно)</td></tr></table>"""
        def response(url, *args, **kwargs):
            self.assertFalse(kwargs["local"])
            self.assertNotIn("apikey", url)
            self.assertNotIn("external.invalid", url)
            if "/download/" in url:
                return b"metadata", headers
            return (listing if "/search/" in url else page).encode(), headers
        with patch("media.jackett._get", side_effect=response) as get:
            rutor = RuTor()
            rows, notes = rutor.search("зеркала", [])
            self.assertEqual(len(rows), 2)
            self.assertIn("/search/0/11/100/2/", get.call_args_list[0].args[0])
            self.assertEqual(rows[0]["id"], "26764")
            self.assertEqual(rows[0]["readers"], ["Ирина Ерисанова"])
            self.assertEqual(rows[0]["seeds"], 2)
            self.assertEqual(rows[0]["observed"], 1704099600)
            self.assertEqual(rows[1]["torrent"], "")
            self.assertEqual(rutor.download(rows[0]["torrent"]), b"metadata")
            self.assertEqual(get.call_args.args[0], "https://d.rutor.info/download/26764")
            self.assertTrue(any("magnet" in n for n in notes))
            with self.assertRaises(JackettError):
                rutor.download("https://external.invalid/torrent/1")

    def test_public_search_distinguishes_unavailable_site_from_empty_results(self):
        from media.jackett import RuTor

        with patch("media.jackett._get", side_effect=JackettError("Источник недоступен")) as get:
            with self.assertRaisesRegex(JackettError, "RuTor недоступен"):
                RuTor().search("", ["Первый", "Второй"])
            self.assertEqual(get.call_count, 2)
        with patch("media.jackett._get", return_value=(b'<div id="index"></div>', Message())):
            self.assertEqual(RuTor().search("длинное название", []), ([], []))
