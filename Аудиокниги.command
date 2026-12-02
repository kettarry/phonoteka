#!/bin/zsh
cd -- "${0:A:h}" || exit 1
export PYTHONDONTWRITEBYTECODE=1
exec /usr/bin/env python3 -m media.server "$@"
