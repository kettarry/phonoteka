"""Validate torrent metainfo before offering it as a download."""
import re


class MetainfoError(ValueError):
    """Fixed diagnostic safe to show in the browser."""


def validate(data):
    message = "Источник вернул повреждённый .torrent или страницу сайта. Проверьте вход в трекер."
    if not isinstance(data, bytes) or len(data) > 16 * 1024 * 1024:
        raise MetainfoError(message)
    if data.lstrip().startswith(b"<"):
        raise MetainfoError("Источник вернул страницу сайта вместо .torrent. Проверьте авторизацию в Jackett.")
    offset = 0

    def parse(depth):
        nonlocal offset
        if depth > 64:
            raise ValueError
        tag = data[offset:offset+1]
        if tag in (b"d", b"l"):
            offset += 1
            obj = {} if tag == b"d" else []
            while data[offset:offset+1] != b"e":
                child = parse(depth + 1)
                if isinstance(obj, dict):
                    if not isinstance(child, bytes) or child in obj:
                        raise ValueError
                    obj[child] = parse(depth + 1)
                else:
                    obj.append(child)
            offset += 1
            return obj
        if tag == b"i":
            end = data.index(b"e", offset + 1)
            raw = data[offset+1:end]
            if not re.fullmatch(rb"(0|-?[1-9][0-9]{0,18})", raw):
                raise ValueError
            offset = end + 1
            return int(raw)
        end = data.index(b":", offset, offset + 12)
        raw = data[offset:end]
        if not re.fullmatch(rb"0|[1-9][0-9]*", raw):
            raise ValueError
        start = end + 1
        offset = start + int(raw)
        if offset > len(data):
            raise ValueError
        return data[start:offset]

    try:
        meta = parse(0)
        info = meta[b"info"]
        if offset != len(data) or not isinstance(info[b"name"], bytes) or not info[b"name"]:
            raise ValueError
        length = info[b"piece length"]
        if not isinstance(length, int) or length <= 0:
            raise ValueError
        if info.get(b"meta version") == 2:
            if not isinstance(info.get(b"file tree"), dict) or not info[b"file tree"]:
                raise ValueError
        else:
            if b"files" in info:
                files = info[b"files"]
                if not isinstance(files, list) or not files:
                    raise ValueError
                lengths = [f[b"length"] for f in files]
                if not all(isinstance(f.get(b"path"), list) and f[b"path"] and
                           all(isinstance(part, bytes) and part for part in f[b"path"]) for f in files):
                    raise ValueError
            else:
                lengths = [info[b"length"]]
            pieces = info[b"pieces"]
            if not all(isinstance(n, int) and n >= 0 for n in lengths) or not isinstance(pieces, bytes):
                raise ValueError
            if len(pieces) != 20 * ((sum(lengths) + length - 1) // length):
                raise ValueError
    except (ValueError, IndexError, KeyError, TypeError, AttributeError):
        raise MetainfoError(message) from None
