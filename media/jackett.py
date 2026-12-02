"""Адаптеры торрентов для локального Jackett и публичного каталога RuTor."""

import concurrent.futures
import hashlib
from datetime import datetime
import re
import time
import xml.etree.ElementTree as ET
from email.utils import parsedate_to_datetime
from html.parser import HTMLParser
from http.client import HTTPException
from urllib.error import HTTPError, URLError
from urllib.parse import parse_qs, quote, urlencode, urljoin, urlsplit
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener
from zoneinfo import ZoneInfo

from .candidates import balanced


AUDIOBOOK = "3030"
MAX_CARDS = 16
MAX_TORRENT = 16 * 1024 * 1024
DETAILS = {
    "kinozal": ({"kinozal.me", "kinozal.guru", "kinozal.tv"}, "/details.php", "id"),
    "rutracker": ({"rutracker.org", "rutracker.net"}, "/forum/viewtopic.php", "t"),
}
FIELDS = {
    "genre": r"жанр|тип(?: издания)?|формат",
    "audio_language": r"язык (?:аудиокниги|аудиодорожки|озвучки|записи|аудио|начитки)|(?:audio|spoken|narration) language",
    "language": r"язык|language",
    "reader": r"исполнител[ьи]|чтец(?:ы)?|(?:текст )?чита(?:ет|ют)|озвучива(?:ет|ют)|narrators?|read by",
    "author": r"автор(?:ы| книги| произведения)?|authors?",
    "duration": r"продолжительность|время звучания|длительность|duration",
    "seeds": r"сиды|сидов|раздают|seeders",
}
LABELS = "|".join(f"(?:{pattern})" for pattern in FIELDS.values())


LANGUAGE_FIELD = re.compile(
    rf"(?<![\w-])(?:(?P<audio>{FIELDS['audio_language']})|{FIELDS['language']})[ \t]*:[ \t]*"
    rf"(?P<value>[^\n\r\]|;]{{0,300}}?)(?=\s+(?:{LABELS})\s*:|[\n\r\]|;]|$)", re.I,
)


class JackettError(RuntimeError):
    """Сообщение пригодно для вывода в интерфейсе, без исходных URL и параметров."""

    @property
    def public_message(self):
        return str(self)


class _NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def _get(url, limit, *, local, timeout):
    handlers = [_NoRedirect()]
    if local:
        handlers.append(ProxyHandler({}))
    request = Request(url, headers={"User-Agent": "MediaSearch/1.0", "Accept-Encoding": "identity"})
    try:
        with build_opener(*handlers).open(request, timeout=timeout) as response:
            data = response.read(limit + 1)
            if len(data) > limit:
                raise JackettError("Ответ источника превышает допустимый размер.")
            return data, response.headers
    except HTTPError as exc:
        with exc:
            if (exc.headers.get("Location") or "").lower().startswith("magnet:"):
                raise JackettError("Источник предлагает только magnet-ссылку.") from None
            if exc.code in (401, 403):
                message = "Доступ отклонён. Проверьте ключ и настройки трекера в Jackett." if local else "Источник отклонил запрос."
                raise JackettError(message) from None
            if exc.code == 429:
                raise JackettError("Источник ограничил частоту запросов. Повторите поиск позже.") from None
            raise JackettError(f"Источник ответил ошибкой HTTP {exc.code}.") from None
    except (URLError, OSError, HTTPException, ValueError):
        raise JackettError("Источник недоступен. Проверьте подключение и повторите запрос.") from None


class _PageText(HTMLParser):
    """Сохраняет границы строк, объединяет текст и выделенные inline-метки."""

    blocks = {"br", "p", "div", "tr", "li", "h1", "h2", "hr"}

    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.chunks = []
        self.hidden = False

    def handle_starttag(self, tag, attrs):
        if tag in {"script", "style"}:
            self.hidden = True
        if tag in self.blocks:
            self.chunks.append("\n")
        if tag == "td":
            self.chunks.append(" ")

    def handle_endtag(self, tag):
        if tag in {"script", "style"}:
            self.hidden = False
        if tag in self.blocks:
            self.chunks.append("\n")

    def handle_data(self, data):
        if not self.hidden:
            self.chunks.append(data)


def _text(markup):
    parser = _PageText()
    parser.feed(markup)
    return "".join(parser.chunks)


def _field(text, name):
    marker = re.search(
        rf"(?:^|[\[|(])\s*(?:{FIELDS[name]})\s*:\s*([^\n\]|]{{1,300}})",
        text, re.I | re.M,
    )
    if not marker:
        return ""
    return re.split(rf"\s+(?:{LABELS})\s*:", marker[1], maxsplit=1, flags=re.I)[0].strip()


def _russian(value):
    return bool(re.fullmatch(r"(?:русский(?: язык)?|russian|rus|ru|рус)(?:\s*\((?:rus|ru|russian|русский)\))?[.!]?", value.strip(), re.I))


def _publisher_confirms_russian(title, text):
    # A character speaking Russian in the plot is not evidence of narration.
    # Accept a publisher presenting this recording and naming its spoken language.
    foreign = r"\b(?:en|eng|de|deu|ger|fr|fra|fre|es|spa|uk|ukr|pl|pol|it|ita|english|немецкий|английский|французский)\b"
    if any(re.search(foreign, tag, re.I) for tag in re.findall(r"\[([^\[\]]+)\]", title)):
        return False
    statements = re.findall(r"(?:^|[.!?]\s+)\s*(?:Описание:\s*)?(?:Аудиокнига|Аудиоверсия|Аудиозапись) "
                            r"(?:прочитана|озвучена|записана) на ([^.!?\n]+)", text, re.I | re.M)
    if statements:
        return all(language.casefold().strip() == "русском языке" for language in statements)
    announcement = re.compile(
        r'^\s*Описание:\s*Издатель(?:ский дом|ство)\s+[^\n]{1,100}? представляет '
        r'[^\n]{0,150}?аудиоверсию книги\s+[^"«\n]{0,100}["«](?P<work>[^"»\n]{2,180})["»]\.'
        r'\s+Теперь (?P<subject>[\w -]{2,80}) говорит по-русски[!.]', re.I | re.M,
    )
    def normalized(value):
        return " " + " ".join(re.findall(r"[^\W_]+", value.casefold().replace("ё", "е"))) + " "

    for match in announcement.finditer(text):
        work = normalized(match["work"])
        if work in normalized(title) and normalized(match["subject"]) in work:
            return True
    return False


def _russian_recording(candidate, card_text, *, publisher_description=False):
    audio = list(candidate.get("audio_languages", ()))
    general = list(candidate.get("languages", ()))
    for text in (card_text, candidate.get("description", ""), candidate["title"]):
        for match in LANGUAGE_FIELD.finditer(text):
            values = audio if match["audio"] else general
            values.append(match["value"].strip(" ,"))
    evidence = audio or general
    if evidence:
        return all(_russian(value) for value in evidence)
    if publisher_description and _publisher_confirms_russian(candidate["title"], card_text):
        return True
    return bool(re.search(r"\[(?:RUS|RU|РУС)\]", candidate["title"], re.I))


def _names(value):
    return list(dict.fromkeys(name.strip() for name in re.split(r"\s*[,;/|]\s*|\s+и\s+", value) if name.strip()))


def _number(value):
    if value is not None and re.fullmatch(r"[0-9]{1,18}", str(value).strip()):
        return int(value)
    return None


def _decode_page(data, headers):
    declared = headers.get_content_charset()
    match = re.search(rb"charset\s*=\s*[\"']?([a-zA-Z0-9_-]+)", data[:4096], re.I)
    for encoding in (declared, match[1].decode("ascii") if match else None, "utf-8", "cp1251"):
        if encoding:
            try:
                return data.decode(encoding)
            except (UnicodeError, LookupError):
                continue
    return data.decode("utf-8", "replace")


def _page_observed(headers):
    now = time.time()
    try:
        date = parsedate_to_datetime(headers["Date"]).timestamp()
        return min(now, date, now - int(headers.get("Age", "0")))
    except (ValueError, TypeError, OverflowError):
        return None


class _Offline(JackettError):
    """Ни один адрес источника не ответил."""


class _Tracker:
    kinds = {"audiobook"}
    title_search_only = True

    def _card_url(self, url):
        if self.source == "rutor":
            try:
                parts = urlsplit(url)
                match = re.fullmatch(r"/torrent/([0-9]{1,16})(?:/[a-zA-Z0-9_%+.~=-]*)?/?", parts.path)
                if (match and parts.scheme == "https" and parts.hostname in {"rutor.info", "www.rutor.info", "rutor.is", "www.rutor.is", "alt.rutor.info"}
                        and parts.port in {443, None} and parts.username is None):
                    return f"https://{parts.hostname}{parts.path}"
            except ValueError:
                pass
            return ""
        if self.source not in DETAILS:
            return ""
        hosts, path, param = DETAILS[self.source]
        try:
            parts = urlsplit(url)
            ids = parse_qs(parts.query).get(param, [])
            if (parts.scheme == "https" and parts.hostname in hosts and parts.port in {443, None}
                    and parts.username is None and parts.path == path and len(ids) == 1
                    and re.fullmatch(r"[0-9]{1,16}", ids[0])):
                return f"https://{parts.hostname}{path}?{param}={ids[0]}"
        except ValueError:
            pass
        return ""

    def _card(self, url):
        data, headers = _get(url, 1024 * 1024, local=False, timeout=4)
        markup = _decode_page(data, headers)
        if self.source == "rutracker":
            # Other forum posts can discuss different editions or languages.
            body = re.search(r"""<div\b[^>]*\bclass=["'][^"']*\bpost_body\b[^"']*["'][^>]*>""", markup, re.I)
            if not body:
                return "", None
            markup = re.split(r"""\bid=["']post_\d+["']|\bclass=["']post_btn""", markup[body.end():], maxsplit=1, flags=re.I)[0]
        if self.source == "rutor":
            start = re.search(r"""<table\b[^>]*\bid=["']details["'][^>]*>""", markup, re.I)
            if start:
                markup = markup[start.end():]
            markup = re.split(r"""\bid=["']cem["']|<fieldset\b[^>]*>\s*<legend\b[^>]*>\s*Связанные раздачи""",
                              markup, maxsplit=1, flags=re.I)[0]
        if self.source in {"kinozal", "rutor"}:
            markup = re.split(r"""\bid=["'](?:comments|commentlist)["']|<!--\s*comments""", markup, maxsplit=1, flags=re.I)[0]
        return _text(markup), _page_observed(headers)

    def _release(self, candidate):
        title = candidate["title"]
        description = candidate.get("description", "")
        attrs = candidate.get("attrs", {})
        card_url = candidate["card"]
        fallback = description + "\n" + title
        card_text, observed = "", None
        card_error = False
        if card_url:
            try:
                card_text, observed = self._card(card_url)
                card_error = not bool(card_text.strip())
            except JackettError:
                card_error = True

        # RuTor classifies every search hit as Other. Verify the medium from
        # the release title or labelled description, never an incidental word
        # in a movie synopsis.
        if self.source == "rutor":
            audio = r"\b(?:аудиокниг[аи]|аудиоспектакль|радиоспектакль|audiobook)\b"
            genre = re.findall(r"^\s*(?:жанр|тип(?: издания)?|формат)\s*:\s*([^\n]{1,150})", card_text, re.I | re.M)
            audio_year = re.search(r"^\s*Год издания аудио\s*книги\s*:\s*[12]\d{3}\b", card_text, re.I | re.M)
            if not audio_year and not any(re.search(audio, evidence, re.I) for evidence in [title, *genre]):
                return None, card_error, "kind"

        if not _russian_recording(candidate, card_text, publisher_description=self.source == "rutor"):
            return None, card_error, "language"

        def field(name):
            return _field(card_text, name) or _field(fallback, name) or attrs.get(name, "")

        card_seeds = _number(_field(card_text, "seeds"))
        if self.source == "rutor" and card_seeds is None:
            row = re.search(r"^\s*Раздают[ \t]+([0-9]+)\s*$", card_text, re.I | re.M)
            if row:
                card_seeds = int(row[1])
        seeds = _number(attrs.get("seeders"))
        if self.source == "rutor" and card_seeds:
            seen = re.search(r"^\s*Сидер замечен\s+(\d{2}-\d{2}-\d{4} \d{2}:\d{2}:\d{2})", card_text, re.M | re.I)
            if seen:
                try:
                    observed = datetime.strptime(seen[1], "%d-%m-%Y %H:%M:%S").replace(tzinfo=ZoneInfo("Europe/Moscow")).timestamp()
                except ValueError:
                    observed = None
        if self.source == "rutracker" and seeds == 0:
            seeds = None
        # Known indexers read an actual seeder counter from their search page.
        # cache=false requests a new observation, not the timestamp of a release.
        if card_seeds is None and seeds is not None and self.source in {"rutor", "rutracker", "kinozal"}:
            observed = candidate.get("observed")
        return {
            "id": candidate["id"], "title": title, "author": field("author"),
            "readers": _names(field("reader") or attrs.get("narrator", "")),
            "size": candidate.get("size"),
            "duration": field("duration"), "seeds": card_seeds if card_seeds is not None else seeds,
            "observed": observed if card_seeds is not None or seeds is not None else None, "torrent": candidate["torrent"],
        }, card_error, None

    def search(self, query, readers, *, kind="audiobook"):
        terms = [query] if query else list(dict.fromkeys(filter(None, readers)))
        groups = []
        warnings = []
        failed = 0
        for term in terms:
            try:
                items = self._candidates(term, by_reader=not query)
            except _Offline:
                raise
            except JackettError as exc:
                failed += 1
                if failed == len(terms):
                    raise
                warnings.append(str(exc))
                continue
            groups.append(items)

        candidates = balanced(groups, key=lambda row: row["id"])

        if readers and self.title_search_only:
            warnings.append("Поиск по чтецам частичный: трекер может искать имена только в заголовках.")
        if len(candidates) >= MAX_CARDS:
            warnings.append(f"Проверяются первые {MAX_CARDS} карточек. Уточните запрос для других результатов.")
        releases = []
        rejected = {"kind": 0, "language": 0}
        card_failures = False
        unavailable = False
        with concurrent.futures.ThreadPoolExecutor(max_workers=3) as executor:
            jobs = [executor.submit(self._release, candidate) for candidate in candidates[:MAX_CARDS]]
            for job in jobs:
                release, problem, reason = job.result()
                if reason:
                    rejected[reason] += 1
                card_failures |= problem
                if release is not None:
                    releases.append(release)
                    unavailable |= not bool(release["torrent"])
        if card_failures:
            warnings.append("Часть карточек недоступна. Язык и состав чтецов удалось проверить не везде.")
        if candidates and not releases:
            warnings.append(f"Найдено кандидатов: {len(candidates)}.")
        if rejected["kind"]:
            warnings.append(f"Тип «аудиокнига» не подтверждён: {rejected['kind']}.")
        if rejected["language"]:
            warnings.append(f"Русский язык озвучки не подтверждён: {rejected['language']}.")
        if unavailable:
            warnings.append("У части раздач нет ссылки на .torrent. Источник может предлагать только magnet.")
        return releases, list(dict.fromkeys(warnings))


class Jackett(_Tracker):
    def __init__(self, source, base, key):
        if not isinstance(source, str) or not re.fullmatch(r"[a-z0-9][a-z0-9-]{0,80}", source) or source == "all":
            raise ValueError("Укажите идентификатор отдельного индексатора Jackett.")
        url = urlsplit(base)
        if (url.scheme not in {"http", "https"} or url.hostname not in {"127.0.0.1", "::1", "localhost"}
                or url.username is not None or url.password is not None or url.query or url.fragment):
            raise ValueError("Укажите локальный HTTP-адрес Jackett.")
        self.source = source
        self.base = base.rstrip("/")
        self.key = key

    def _feed(self, term):
        if not self.key:
            raise JackettError("Укажите API-ключ локального Jackett в настройках.")
        params = urlencode({
            "apikey": self.key, "t": "search", "cat": "8000" if self.source == "rutor" else AUDIOBOOK,
            "q": term, "limit": MAX_CARDS, "cache": "false",
        })
        url = f"{self.base}/api/v2.0/indexers/{self.source}/results/torznab/api?{params}"
        data, _ = _get(url, 2 * 1024 * 1024, local=True, timeout=20)
        try:
            if b"<!DOCTYPE" in data.upper():
                raise ET.ParseError()
            root = ET.fromstring(data)
        except ET.ParseError:
            raise JackettError("Ответ Jackett не является лентой Torznab. Проверьте адрес сервера.") from None
        if root.tag == "error":
            messages = {"100": "Jackett отклонил API-ключ.", "201": "Индексатор не подключён. Откройте настройки этого трекера в Jackett и проверьте результат Test."}
            raise JackettError(messages.get(root.get("code"), "Jackett не смог выполнить поиск."))
        channel = root.find("channel")
        if root.tag != "rss" or channel is None:
            raise JackettError("Jackett вернул неизвестный формат выдачи.")
        return channel.findall("item")

    def _token(self, url):
        # Jackett binds each opaque path to its indexer. Keep only the path and
        # reconstruct our own local endpoint so cache entries never store API keys.
        try:
            parts = urlsplit(url)
            if parts.path.rstrip("/") != urlsplit(self.base).path + "/dl/" + self.source:
                return ""
            token = parse_qs(parts.query, max_num_fields=16).get("path", [""])[0]
            return token if re.fullmatch(r"[\w=-]{1,16384}", token, re.ASCII) else ""
        except ValueError:
            return ""

    def _candidates(self, term, *, by_reader=False):
        queried_at = time.time()
        rows = []
        for item in self._feed(term):
            attributes = item.findall("{*}attr")
            attrs = {entry.get("name"): entry.get("value", "") for entry in attributes}
            # A record may carry several language attributes. Keep all evidence
            # from that release; the RSS channel language only describes the site.
            languages = [entry.text for entry in item.findall("language") if entry.text]
            audio_languages = []
            for entry in attributes:
                name = (entry.get("name") or "").lower().replace("_", "").replace("-", "")
                if name == "language":
                    languages.append(entry.get("value", ""))
                elif name in {"audiolanguage", "spokenlanguage", "narrationlanguage"}:
                    audio_languages.append(entry.get("value", ""))
            categories = {entry.text for entry in item.findall("category")}
            categories.update(entry.get("value") for entry in attributes if entry.get("name") == "category")
            expected = "8000" if self.source == "rutor" else AUDIOBOOK
            if expected not in categories or not item.findtext("title"):
                continue
            guid = item.findtext("guid") or ""
            card = self._card_url(item.findtext("comments") or guid)
            identity = card or guid or item.findtext("comments") or item.findtext("link")
            if not identity:
                continue
            enclosure = item.find("enclosure")
            url = enclosure.get("url") if enclosure is not None else ""
            size = enclosure.get("length") if enclosure is not None else ""
            rows.append({
                "id": hashlib.sha256(identity.encode()).hexdigest(),
                "card": card, "title": item.findtext("title").strip(),
                "description": _text(item.findtext("description") or ""), "attrs": attrs,
                "languages": languages, "audio_languages": audio_languages,
                "size": _number(item.findtext("size") or size), "observed": queried_at,
                "torrent": self._token(url or item.findtext("link") or ""),
            })
        return rows

    def download(self, torrent):
        if not self.key or not isinstance(torrent, str) or not re.fullmatch(r"[\w=-]{1,16384}", torrent, re.ASCII):
            raise JackettError("Ссылка на .torrent недоступна. Повторите поиск.")
        params = urlencode({"path": torrent, "jackett_apikey": self.key, "file": "audiobook"})
        data, _ = _get(f"{self.base}/dl/{self.source}/?{params}", MAX_TORRENT, local=True, timeout=20)
        return data


class _RuTorRows(HTMLParser):
    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.rows = []
        self.row = None
        self.field = ""
        self.saw_search = False

    def handle_starttag(self, tag, attributes):
        attrs = dict(attributes)
        if attrs.get("id") == "index":
            self.saw_search = True
        if tag == "tr" and self.saw_search:
            self.row = {"title": "", "card": "", "download": "", "seeders": "", "text": ""}
        if self.row is None:
            return
        if tag == "a":
            href = attrs.get("href") or ""
            if href.startswith("/torrent/"):
                self.row["card"] = href
                self.field = "title"
            elif "downgif" in (attrs.get("class") or "").split():
                self.row["download"] = href
        elif tag == "span" and "green" in (attrs.get("class") or "").split():
            self.field = "seeders"

    def handle_endtag(self, tag):
        if tag in {"a", "span", "td"}:
            self.field = ""
        if tag == "tr" and self.row is not None:
            if self.row["card"] and self.row["title"].strip():
                self.rows.append(self.row)
            self.row = None

    def handle_data(self, data):
        if self.row is not None:
            self.row["text"] += " " + data
            if self.field:
                self.row[self.field] += data


class RuTor(_Tracker):
    """Публичный поиск без ключей и учётных записей, только на доменах RuTor."""

    source = "rutor"
    title_search_only = False
    sites = ("https://rutor.is", "https://rutor.info")

    def _candidates(self, term, *, by_reader=False):
        # Section 11 contains printed and audio books. 010 searches descriptions
        # as well, so narrator names need not be present in release titles.
        mode = "010" if by_reader else "100"
        path = f"/search/0/11/{mode}/2/" + quote(term, safe="")
        rows, observed = self._rows(path)
        # Older catalog entries often include explicit language metadata missing
        # on recent uploads. Interleave both windows for narrator searches.
        if by_reader and rows:
            try:
                older, older_time = self._rows(f"/search/0/11/{mode}/1/" + quote(term, safe=""))
            except _Offline:
                older, older_time = [], None
        else:
            older, older_time = [], None
        found = []
        for i in range(max(len(rows), len(older))):
            for batch, timestamp in ((rows, observed), (older, older_time)):
                if i < len(batch):
                    row, site = batch[i]
                    candidate = self._candidate(site, row, timestamp)
                    if candidate:
                        found.append(candidate)
        return found

    def _rows(self, path):
        for site in self.sites:
            try:
                data, headers = _get(site + path, 2 * 1024 * 1024, local=False, timeout=3)
                page = _decode_page(data, headers)
                parser = _RuTorRows()
                parser.feed(page)
                if parser.rows or parser.saw_search or re.search(r"ничего не найдено|раздач не найдено", page, re.I):
                    return [(row, site) for row in parser.rows], _page_observed(headers)
            except JackettError:
                continue
        raise _Offline("Поиск RuTor недоступен. Повторите запрос позже.")

    def _candidate(self, site, row, observed):
        card = self._card_url(urljoin(site, row["card"]))
        if not card:
            return None
        topic = urlsplit(card).path.split("/")[2]
        target = urlsplit(urljoin(site, row["download"]))
        valid_torrent = (
            target.scheme in {"http", "https"} and target.hostname in {"rutor.info", "rutor.is", "d.rutor.info", "d.rutor.is"}
            and target.path.rstrip("/") == f"/download/{topic}" and target.username is None
        )
        size = re.search(r"([0-9]+(?:[.,][0-9]+)?)\s*(kB|MB|GB|TB)\b", row["text"], re.I)
        units = {"kb": 1, "mb": 2, "gb": 3, "tb": 4}
        return {
            "id": topic, "title": row["title"].strip(), "card": card,
            "torrent": topic if valid_torrent else "", "attrs": {"seeders": row["seeders"].strip()},
            "observed": observed,
            "size": int(float(size[1].replace(",", ".")) * 1024 ** units[size[2].lower()]) if size else None,
        }

    def download(self, torrent):
        if not isinstance(torrent, str) or not re.fullmatch(r"[0-9]{1,16}", torrent):
            raise JackettError("У этой раздачи нет ссылки на .torrent.")
        data, _ = _get(f"https://d.rutor.info/download/{torrent}", MAX_TORRENT, local=False, timeout=10)
        return data
