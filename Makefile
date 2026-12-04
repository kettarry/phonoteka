NATIVE_FLAGS := -target arm64-apple-macos14.0 -parse-as-library -module-cache-path dist/native-build/modules

.PHONY: native-app native-test native-dmg native-release native-update native-update-key
native-app:
	bash packaging/macos/build.sh app

native-dmg:
	bash packaging/macos/build.sh dmg

native-update-key:
	bash packaging/macos/build.sh update-key

native-update:
	bash packaging/macos/build.sh update

native-release:
	bash packaging/macos/build.sh release

native-test:
	mkdir -p dist/native-build
	xcrun swiftc $(NATIVE_FLAGS) native/SearchState.swift native/Favorites.swift native/HelperClient.swift native/Tests/SearchStateTests.swift -o dist/native-build/state-tests
	dist/native-build/state-tests
	xcrun swiftc $(NATIVE_FLAGS) -D COVER_IMAGE_TESTS native/CoverImages.swift native/Tests/CoverImagesTests.swift -o dist/native-build/cover-tests
	dist/native-build/cover-tests
	xcrun swiftc -target arm64-apple-macos14.0 -module-cache-path dist/native-build/modules -D LOGIN_POLICY_TESTS cmd/tracker-login/main.swift cmd/tracker-login/LoginPolicyTests.swift -o dist/native-build/login-policy-tests
	dist/native-build/login-policy-tests

.PHONY: ci
ci:
	git diff --cached --check "$$(git hash-object -t tree /dev/null)"
