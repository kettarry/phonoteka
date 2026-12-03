#!/bin/zsh
cd -- "${0:A:h}" || exit 1
if [[ -x ./tracker-login && -x ./media-search ]]; then
  exec ./media-search "$@"
fi
if [[ -x ./dist/Фонотека/tracker-login && -x ./dist/Фонотека/media-search ]]; then
  exec ./dist/Фонотека/media-search "$@"
fi
print -u2 'Откройте Аудиокниги.command из собранной папки Фонотека. Для сборки из исходников выполните make macos.'
exit 1
