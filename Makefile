.PHONY: macos
macos:
	mkdir -p dist/Фонотека
	go build -trimpath -o dist/Фонотека/media-search ./cmd/media-search
	go build -trimpath -o dist/Фонотека/import-rutracker-catalog ./cmd/import-rutracker-catalog
	swiftc -O cmd/tracker-login/main.swift -o dist/Фонотека/tracker-login
	cp Аудиокниги.command dist/Фонотека/
ifdef CATALOG_ARCHIVE
	dist/Фонотека/import-rutracker-catalog --archive "$(CATALOG_ARCHIVE)" --output dist/Фонотека/rutracker-books.sqlite
endif
