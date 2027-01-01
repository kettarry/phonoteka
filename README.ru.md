# Фонотека

![Фонотека](docs/media/banner.svg)

[![Latest release](https://img.shields.io/github/v/release/kettarry/phonoteka?display_name=tag&sort=date&style=flat)](https://github.com/kettarry/phonoteka/releases/latest)
[![CI](https://img.shields.io/github/actions/workflow/status/kettarry/phonoteka/ci.yml?branch=main&label=CI&style=flat)](https://github.com/kettarry/phonoteka/actions/workflows/ci.yml?query=branch%3Amain)
[![Go coverage](https://img.shields.io/badge/dynamic/json?url=https%3A%2F%2Fapi.github.com%2Frepos%2Fkettarry%2Fphonoteka%2Fcommits%2Fmain%2Fcheck-runs%3Fcheck_name%3DGo%2520coverage&query=%24.check_runs%5B0%5D.output.title&label=Go%20coverage&color=brightgreen&style=flat)](https://github.com/kettarry/phonoteka/actions/workflows/ci.yml?query=branch%3Amain)
[![License](https://img.shields.io/github/license/kettarry/phonoteka?style=flat)](LICENSE)

[English](README.md) · **Русский** | **[Скачать DMG](https://github.com/kettarry/phonoteka/releases/download/v1.3.1-macos/Phonoteka-1.3.1-arm64.dmg)** · [Поиск](#от-поиска-до-прослушивания) · [Что нового в 1.3.1](https://github.com/kettarry/phonoteka/releases/tag/v1.3.1-macos) · [Обратная связь](https://github.com/kettarry/phonoteka/issues)

Ищите русскоязычные аудиокниги по названию, автору или голосу любимого чтеца. Фонотека собирает исполнения из LibriVox, RuTracker, RuTor, NNM-Club и Кинозала в одном окне на Mac. В карточке записи можно сравнить чтецов и длительность, скачать книгу или отложить её на потом.

**Apple Silicon · macOS 14 и новее · Интерфейс на русском**

![Поиск «Гарри Поттер» на NNM-Club. Выбран сборник из семи книг в исполнении Александра Клюквина](docs/screenshots/search.jpg)

## Установка

Если вы запускали `Аудиокниги.command`, сначала завершите её через `Ctrl+C`.

1. Откройте скачанный DMG и перетащите **Фонотеку** в **Программы**.
2. Запустите Фонотеку из **Программ**. У сборки 1.3.1 нет нотариализации Apple. Если macOS запросит подтверждение, следуйте [инструкции Apple для первого запуска](https://support.apple.com/ru-ru/102445).

## Обновление приложения

Начиная с версии 1.3.0, Фонотека при работе раз в сутки проверяет стабильные выпуски на GitHub. Когда появляется новая версия, приложение предлагает установить её и перезапуститься. Обновление можно отложить. Для проверки в любой момент выберите **Фонотека → Проверить обновления…**. Автоматическую проверку можно отключить в настройках (⌘,).

С версии 1.2.0 и более ранних потребуется один раз обновиться вручную. Скачайте DMG из [последнего выпуска](https://github.com/kettarry/phonoteka/releases/latest), завершите Фонотеку и замените её в папке **Программы**. Избранное и настройки хранятся отдельно от приложения.

## От поиска до прослушивания

- **Поиск по чтецу.** В строке **Чтецы** нажмите **Добавить…**, введите имя и нажмите **Найти**. Можно уточнить запрос названием книги или автором.
- **Скачивание.** В карточке LibriVox нажмите **Сохранить аудиокнигу…**. Для раздачи выберите **Сохранить .torrent…** или **Войти и сохранить .torrent…** и откройте файл в торрент-клиенте. Если трекер запросит проверку браузера, выберите **Скачать через браузер…**. Если язык записи не подтверждён, сохранить файл напрямую нельзя. Перейдите на сайт источника, например по ссылке **Открыть на NNM-Club**.
- **Избранное.** Нажмите **Добавить в избранное** в карточке. На полке можно сгруппировать записи по дате добавления, чтецу или автору.

![Избранное по дате добавления. У сборника «Гарри Поттер 1–7» видна обложка из семи книг](docs/screenshots/favorites.jpg)

[Домены, с которых Фонотека загружает обложки](native/README.md#домены-изображений)

## Сборка из исходников

На Mac с Apple Silicon понадобятся Go 1.26 или новее и инструменты командной строки Xcode.

```sh
git clone https://github.com/kettarry/phonoteka.git
cd phonoteka
make native-test native-app
open dist/Фонотека.app --args --fixture
```

Команда открывает приложение с тестовой библиотекой. Чтобы искать в настоящих источниках, закройте его и запустите `open dist/Фонотека.app`. Сборка DMG, тесты Xcode и запуск с отдельным профилем описаны в [руководстве разработчика](native/README.md).

В каждом pull request CI на Linux собирает Go-пакеты, запускает тесты с детектором гонок и измеряет покрытие Go. Приложение и установочный DMG собираются на Mac автора выпуска. Процент виден в сводке запуска CI, минимальный порог — 75%. Отдельная проверка ищет известные уязвимости Go и секреты в истории Git.

Ошибки и предложения можно оставить в [Issues](https://github.com/kettarry/phonoteka/issues). Для сообщений об уязвимостях есть [отдельный порядок](SECURITY.ru.md).

[Проверки безопасности](https://github.com/kettarry/phonoteka/actions/workflows/security.yml)
