# Phonoteka

![Phonoteka](docs/media/banner.svg)

[![Latest release](https://img.shields.io/github/v/release/kettarry/phonoteka?display_name=tag&sort=date&style=flat)](https://github.com/kettarry/phonoteka/releases/latest)
[![CI](https://img.shields.io/github/actions/workflow/status/kettarry/phonoteka/ci.yml?branch=main&label=CI&style=flat)](https://github.com/kettarry/phonoteka/actions/workflows/ci.yml?query=branch%3Amain)
[![Go coverage](https://img.shields.io/badge/dynamic/json?url=https%3A%2F%2Fapi.github.com%2Frepos%2Fkettarry%2Fphonoteka%2Fcommits%2Fmain%2Fcheck-runs%3Fcheck_name%3DGo%2520coverage&query=%24.check_runs%5B0%5D.output.title&label=Go%20coverage&color=brightgreen&style=flat)](https://github.com/kettarry/phonoteka/actions/workflows/ci.yml?query=branch%3Amain)
[![License](https://img.shields.io/github/license/kettarry/phonoteka?style=flat)](LICENSE)

**English** · [Русский](README.ru.md) | **[Download DMG](https://github.com/kettarry/phonoteka/releases/download/v1.3.1-macos/Phonoteka-1.3.1-arm64.dmg)** · [Find a narrator](#find-a-narrator) · [What’s new in 1.3.1](https://github.com/kettarry/phonoteka/releases/tag/v1.3.1-macos) · [Issues](https://github.com/kettarry/phonoteka/issues)

Find Russian audiobooks by title, author or narrator. Compare narrators and running times across LibriVox, RuTracker, RuTor, NNM-Club and Kinozal. Save a recording for later or download it from the search results.

**Apple Silicon · macOS 14 or later · Russian interface**

[![Search results with a narrator, running time and recording details](docs/screenshots/search.jpg)](docs/screenshots/search.jpg)

## Install on your Mac

If `Аудиокниги.command` is still running, stop it with `Ctrl+C` first.

1. Open the DMG. Drag **Фонотека** to **Applications**.
2. Open **Фонотека** from **Applications**. Version 1.3.1 does not have Apple notarization. If macOS asks for confirmation, see [Apple’s first launch instructions](https://support.apple.com/en-us/102445).

## Find a narrator

1. In **Чтецы**, click **Добавить…**. Enter a name and click **Найти**. Add a title or author to narrow the results.
2. Open a recording. For LibriVox, choose **Сохранить аудиокнигу…**. For a torrent, choose **Сохранить .torrent…** or **Войти и сохранить .torrent…**. Open the saved file in a torrent client. If the tracker requires a browser check, use **Скачать через браузер…**. If the language is unconfirmed, direct saving is unavailable. Use the source link instead, such as **Открыть на NNM-Club**.
3. To keep the recording on your shelf, click **Добавить в избранное**. Group [favorites](docs/screenshots/favorites.jpg) by date added, narrator or author.

## Updates

Since 1.3.0, Phonoteka checks GitHub for stable releases once a day while it runs. You can install and restart or postpone the update. For a manual check, choose **Фонотека → Проверить обновления…**. To disable automatic checks, open Settings (`⌘,`).

For 1.2.0 or earlier, download the [latest DMG](https://github.com/kettarry/phonoteka/releases/latest). Quit Phonoteka and replace it in Applications once. Favorites and settings live outside the app.

## Build from source

Use an Apple Silicon Mac with Go 1.26 or later and Xcode Command Line Tools.

```sh
git clone https://github.com/kettarry/phonoteka.git
cd phonoteka
make native-test native-app
open dist/Фонотека.app --args --fixture
```

This opens a test library. For live searches, quit the app and run `open dist/Фонотека.app`. The [developer guide](native/README.md) covers DMG packaging, Xcode tests and separate profiles. See [cover image sources](native/README.md#домены-изображений). The guide is in Russian.

Linux CI builds the Go packages, runs tests with the race detector and reports coverage against a 75% minimum. Separate checks cover Go vulnerabilities and secrets in Git history. The release maintainer builds the app and DMG on a Mac.

[Report a security issue](SECURITY.md) · [MIT license](LICENSE)

[Security checks](https://github.com/kettarry/phonoteka/actions/workflows/security.yml)
