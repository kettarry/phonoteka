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

NATIVE_FLAGS := -target arm64-apple-macos14.0 -parse-as-library -module-cache-path dist/native-build/modules

.PHONY: native-app native-test native-dmg native-release
native-app:
	bash packaging/macos/build.sh app

native-dmg:
	bash packaging/macos/build.sh dmg

native-release:
	bash packaging/macos/build.sh release

native-test:
	mkdir -p dist/native-build
	xcrun swiftc $(NATIVE_FLAGS) native/SearchState.swift native/Favorites.swift native/HelperClient.swift native/Tests/SearchStateTests.swift -o dist/native-build/state-tests
	dist/native-build/state-tests
	xcrun swiftc -target arm64-apple-macos14.0 -module-cache-path dist/native-build/modules -D LOGIN_POLICY_TESTS cmd/tracker-login/main.swift cmd/tracker-login/LoginPolicyTests.swift -o dist/native-build/login-policy-tests
	dist/native-build/login-policy-tests
