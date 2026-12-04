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

NATIVE_CONTENTS := dist/Фонотека.app/Contents
NATIVE_FLAGS := -target arm64-apple-macos14.0 -parse-as-library -module-cache-path dist/native-build/modules
NATIVE_SOURCES := native/SearchState.swift native/HelperClient.swift native/Phonoteka.swift

.PHONY: native-app native-test
native-app:
	@test "$$(uname -sm)" = "Darwin arm64"
	mkdir -p "$(NATIVE_CONTENTS)/MacOS"
	MACOSX_DEPLOYMENT_TARGET=14.0 CGO_CFLAGS='-O2 -g -mmacosx-version-min=14.0' CGO_LDFLAGS='-mmacosx-version-min=14.0' go build -trimpath -o "$(NATIVE_CONTENTS)/MacOS/native-helper" ./cmd/native-helper
	xcrun swiftc $(NATIVE_FLAGS) -O $(NATIVE_SOURCES) -o "$(NATIVE_CONTENTS)/MacOS/Phonoteka"
	cp native/Info.plist "$(NATIVE_CONTENTS)/"
	codesign --force --sign - "$(NATIVE_CONTENTS)/MacOS/native-helper"
	codesign --force --sign - "dist/Фонотека.app"
	codesign --verify --deep --strict "dist/Фонотека.app"

native-test:
	mkdir -p dist/native-build
	xcrun swiftc $(NATIVE_FLAGS) native/SearchState.swift native/HelperClient.swift native/Tests/SearchStateTests.swift -o dist/native-build/state-tests
	dist/native-build/state-tests
