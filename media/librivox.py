"""Поиск через публичную форму каталога LibriVox и карточки записей."""
from concurrent.futures import ThreadPoolExecutor
from html.parser import HTMLParser
import json
import re
from urllib.parse import quote, urlencode, urlsplit, urlunsplit
from urllib.request import HTTPRedirectHandler, Request, build_opener


from .candidates import balanced


CATALOG = "https://librivox.org/"
CATALOG_HOST = "librivox.org"
ARCHIVE_HOST = "archive.org"
PAGE_LIMIT = 3
BOOK_LIMIT = 30
MAX_HTML = 3 * 1024 * 1024
MAX_TORRENT = 8 * 1024 * 1024

# LibriVox records some Russian readers under romanized catalog names.
ROMAN = str.maketrans(dict(zip(
    "абвгдеёжзийклмнопрстуфхцчшщъыьэюя",
    "a b v g d e e zh z i y k l m n o p r s t u f kh ts ch sh shch _ y _ e yu ya".split(),
)))


def _roman(text):
    return text.casefold().replace("ий", "y").translate(ROMAN).replace("_", "")


def _words(text):
    return re.findall(r"[^\W_]+", text.casefold(), flags=re.UNICODE)


def _allowed(url, domain):
    try:
        parts = urlsplit(url)
        host = parts.hostname or ""
        return (parts.scheme == "https" and parts.port in (None, 443)
                and parts.username is None and parts.password is None
                and (host == domain or host.endswith("." + domain)))
    except ValueError:
        return False


class _Redirects(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        domain = CATALOG_HOST if _allowed(req.full_url, CATALOG_HOST) else ARCHIVE_HOST
        if not _allowed(newurl, domain):
            raise ValueError("Источник перенаправил запрос за пределы своего сайта.")
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def _read(url, domain, limit):
    if not _allowed(url, domain):
        raise ValueError("Недопустимый адрес файла LibriVox.")
    headers = {"User-Agent": "media-search/0.1"}
    if urlsplit(url).path == "/advanced_search":
        headers["X-Requested-With"] = "XMLHttpRequest"
    req = Request(url, headers=headers)
    with build_opener(_Redirects()).open(req, timeout=10) as response:
        payload = response.read(limit + 1)
    if len(payload) > limit:
        raise ValueError("Ответ LibriVox превысил допустимый размер.")
    return payload


class _Element:
    def __init__(self, tag, attrs):
        self.tag = tag
        self.attrs = dict(attrs)
        self.children = []

    def nodes(self, tag):
        for child in self.children:
            if isinstance(child, _Element):
                if child.tag == tag:
                    yield child
                yield from child.nodes(tag)

    def text(self):
        return "".join(c if isinstance(c, str) else c.text() for c in self.children).strip()

    def has_class(self, cls):
        return cls in self.attrs.get("class", "").split()


class _HTML(HTMLParser):
    void = {"area", "base", "br", "col", "embed", "hr", "img", "input", "link",
            "meta", "param", "source", "track", "wbr"}

    def __init__(self, html):
        super().__init__()
        self.root = _Element("document", [])
        self.stack = [self.root]
        self.feed(html)
        self.close()

    def handle_starttag(self, tag, attrs):
        node = _Element(tag, attrs)
        self.stack[-1].children.append(node)
        if tag not in self.void:
            self.stack.append(node)

    def handle_endtag(self, tag):
        for i in range(len(self.stack) - 1, 0, -1):
            if self.stack[i].tag == tag:
                del self.stack[i:]
                return

    def handle_data(self, data):
        self.stack[-1].children.append(data)


def _catalog_search(field, term):
    urls = []
    rejected = 0
    for page in range(1, PAGE_LIMIT + 1):
        params = {"recorded_language": 54, "status": "complete", "search_form": "advanced",
                  "title": "", "author": "", "reader": "", "keywords": "", "genre_id": "", "q": "",
                  "sort_order": "catalog_date", "search_page": page, field: term}
        url = CATALOG + "advanced_search?" + urlencode(params)
        reply = json.loads(_read(url, CATALOG_HOST, MAX_HTML))
        if reply.get("status") != "SUCCESS":
            raise ValueError("LibriVox не вернул результаты поиска.")
        html = reply["results"]
        if html.strip() in {"No results", "No results found"}:
            break
        books = list(_HTML(html).root.nodes("li"))
        if not books:
            raise ValueError("LibriVox вернул неизвестный формат выдачи.")
        for book in books:
            meta = next((p.text() for p in book.nodes("p") if p.has_class("book-meta")), "")
            if meta.split("|")[-1].strip().lower() != "russian":
                rejected += 1
                continue
            link = next((a.attrs.get("href", "") for a in book.nodes("a")
                         if a.has_class("book-cover")), "")
            if _allowed(link, CATALOG_HOST):
                urls.append(link)
        more = any(int(n) > page for n in re.findall(r'data-page_number="(\d+)"',
                                                      reply.get("pagination", "")))
        if not more:
            return urls, rejected, False
        if len(urls) >= BOOK_LIMIT or page == PAGE_LIMIT:
            return urls, rejected, True
    return urls, rejected, False


def _reader_terms(name):
    words = _words(name)
    if not words:
        return []
    # The catalog compares the words in input order. A last name also finds
    # entries in the opposite order; confirm the entire name on each card.
    token = max(words, key=len)
    terms = [token, _roman(token)]
    if len(words) > 1:
        other = max((w for w in words if w != token), key=len, default="")
        if other:
            terms.extend([other, _roman(other)])
    return list(dict.fromkeys(terms))


def _archive_link(node, suffixes):
    for anchor in node.nodes("a"):
        url = anchor.attrs.get("href", "")
        if _allowed(url, ARCHIVE_HOST) and urlsplit(url).path.lower().endswith(suffixes):
            parts = urlsplit(url)
            # Old catalog entries contain a literal space in Archive's format name.
            return urlunsplit(parts._replace(path=quote(parts.path, safe="/%=+&:,;@")))
    return ""


def _book(url, requested):
    root = _HTML(_read(url, CATALOG_HOST, MAX_HTML).decode("utf-8")).root
    labels = [p.text() for p in root.nodes("p") if p.has_class("book-page-genre")]
    if not any(re.fullmatch(r"Language:\s*Russian", label, re.I) for label in labels):
        return None
    headers = [h.text() for h in root.nodes("h1") if h.text()]
    if not headers:
        raise ValueError("В карточке LibriVox пропало название.")
    author = []
    for p in root.nodes("p"):
        if p.has_class("book-page-author"):
            for a in p.nodes("a"):
                author.append(re.sub(r"\s*\([^()]*\d[^()]*\)\s*$", "", a.text()))
    fields = {}
    for dl in root.nodes("dl"):
        label = ""
        for el in dl.children:
            if isinstance(el, _Element):
                if el.tag == "dt":
                    label = el.text().lower().rstrip(":")
                elif el.tag == "dd" and label:
                    fields[label] = el
    readers = []
    reader_nodes = list(root.nodes("td"))
    if "read by" in fields:
        reader_nodes.append(fields["read by"])
    for node in reader_nodes:
        for a in node.nodes("a"):
            href = a.attrs.get("href", "")
            if re.fullmatch(r"https://librivox\.org/reader/\d+/?", href) and a.text():
                readers.append(a.text())
    readers = list(dict.fromkeys(readers))
    aliases = {}
    for reader in readers:
        credit = set(_words(_roman(reader)))
        aliases[reader] = [name for name in requested if
                           set(_words(_roman(name))) and set(_words(_roman(name))) <= credit]
    size = None
    if "zip file size" in fields:
        match = re.fullmatch(r"([0-9]+(?:[.,][0-9]+)?)\s*(KB|MB|GB)", fields["zip file size"].text(), re.I)
        if match:
            power = {"kb": 1, "mb": 2, "gb": 3}[match[2].lower()]
            size = int(float(match[1].replace(",", ".")) * 1024 ** power)
    direct = _archive_link(fields["whole book (zip file)"], ".zip") if "whole book (zip file)" in fields else ""
    if not direct:
        direct = _archive_link(root, ".m4b")
    torrent = _archive_link(fields["download torrent"], ".torrent") if "download torrent" in fields else ""
    return {"id": urlsplit(url).path.strip("/"), "title": headers[-1], "author": ", ".join(author),
            "readers": readers, "reader_aliases": aliases, "size": size, "size_label": "ZIP",
            "duration": fields["running time"].text() if "running time" in fields else "",
            "seeds": None, "observed": None, "direct": direct, "torrent": torrent}


class LibriVox:
    kinds = {"audiobook"}

    def search(self, query, readers, *, kind="audiobook"):
        if query.strip():
            groups = [[("title", query), ("author", query)]]
        else:
            groups = [[("reader", term) for term in _reader_terms(name)] for name in readers]
        terms = dict.fromkeys(term for group in groups for term in group)
        hits = {}
        warnings = []
        rejected = errors = 0
        with ThreadPoolExecutor(max_workers=3) as pool:
            requests = {term: pool.submit(_catalog_search, *term) for term in terms}
            for term, request in requests.items():
                try:
                    found, skipped, truncated = request.result()
                    hits[term] = found
                    rejected += skipped
                    if truncated:
                        warnings.append("Показана часть выдачи LibriVox. Уточните запрос.")
                except (OSError, ValueError, KeyError, TypeError):
                    errors += 1
            if errors and errors == len(terms):
                raise ValueError("Поиск LibriVox временно недоступен. Повторите запрос.")
            if errors:
                warnings.append("Часть запросов к LibriVox не выполнена.")
            urls = balanced([balanced([hits.get(term, []) for term in group]) for group in groups])
            if len(urls) > BOOK_LIMIT:
                warnings.append("Показана часть выдачи LibriVox. Уточните запрос.")
            cards = [pool.submit(_book, url, readers) for url in urls[:BOOK_LIMIT]]
            books = []
            for card in cards:
                try:
                    book = card.result()
                    if book:
                        books.append(book)
                    else:
                        rejected += 1
                except (OSError, ValueError, KeyError, TypeError):
                    warnings.append("Часть карточек LibriVox недоступна. Повторите поиск.")
        if not books and rejected:
            warnings.append(f"Русский язык записи не подтверждён ({rejected}).")
        return books, list(dict.fromkeys(warnings))

    def download(self, torrent):
        if not _allowed(torrent, ARCHIVE_HOST) or not urlsplit(torrent).path.endswith(".torrent"):
            raise ValueError("Недопустимая ссылка на торрент LibriVox.")
        return _read(torrent, ARCHIVE_HOST, MAX_TORRENT)
