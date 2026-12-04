#!/bin/bash
# Called by make, and by the Xcode app target for its embedded executables.
set -euo pipefail

cd "$(dirname "$0")/../.."
root=$PWD
build="$root/dist/native-build"
app="$root/dist/Фонотека.app"
dmg="$root/dist/Фонотека.dmg"
identity=${SIGN_IDENTITY:--}
if [[ $(uname -sm) != "Darwin arm64" ]]; then
    echo "Для сборки нужен Mac с Apple Silicon." >&2
    exit 1
fi
mkdir -p "$build"
stage=$(mktemp -d "$build/package.XXXXXX")
trap 'rm -rf "$stage"' EXIT

sign() {
    local options=(--force --sign "$identity")
    if [[ $identity == "-" ]]; then options+=(--timestamp=none); else options+=(--timestamp); fi
    if [[ $1 != *.dmg ]]; then options+=(--options runtime); fi
    /usr/bin/codesign "${options[@]}" "$1"
}

components() {
    local contents=$1
    local gobin=${GO_BIN:-go}
    if ! command -v "$gobin" >/dev/null && [[ -x /opt/homebrew/bin/go ]]; then gobin=/opt/homebrew/bin/go; fi
    mkdir -p "$contents/MacOS" "$contents/Resources"
    MACOSX_DEPLOYMENT_TARGET=14.0 CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 \
        CGO_CFLAGS="-O2 -g -mmacosx-version-min=14.0" CGO_LDFLAGS="-mmacosx-version-min=14.0" \
        "$gobin" build -trimpath -o "$contents/MacOS/native-helper" ./cmd/native-helper
    xcrun swiftc -target arm64-apple-macos14.0 -O -module-cache-path "$build/modules" \
        cmd/tracker-login/main.swift -o "$contents/MacOS/tracker-login"
    xcrun swiftc -module-cache-path "$build/modules" packaging/macos/icon.swift -o "$stage/render-icon"
    "$stage/render-icon" "$stage/Phonoteka.iconset"
    iconutil -c icns "$stage/Phonoteka.iconset" -o "$contents/Resources/Phonoteka.icns"
    if [[ -n ${CATALOG_SQLITE:-} ]]; then
        local catalog=$CATALOG_SQLITE
        [[ -f $catalog ]]
        [[ $(sqlite3 -readonly "$catalog" 'PRAGMA quick_check;') == ok ]]
        sqlite3 -readonly "$catalog" 'SELECT rowid FROM books LIMIT 1' | /usr/bin/grep -Eq '^[0-9]+$'
        install -m 444 "$catalog" "$contents/Resources/rutracker-books.sqlite"
    elif [[ -e "$contents/Resources/rutracker-books.sqlite" ]]; then
        rm -f "$contents/Resources/rutracker-books.sqlite"
    fi
    sign "$contents/MacOS/tracker-login"
    sign "$contents/MacOS/native-helper"
}

build_app() {
    local bundle="$stage/Фонотека.app"
    components "$bundle/Contents"
    xcrun swiftc -target arm64-apple-macos14.0 -parse-as-library -O -module-cache-path "$build/modules" \
        native/*.swift -o "$bundle/Contents/MacOS/Phonoteka"
    cp native/Info.plist "$bundle/Contents/Info.plist"
    plutil -lint "$bundle/Contents/Info.plist"
    sign "$bundle"
    codesign --verify --deep --strict "$bundle"
    # Both paths are on the same volume. Foundation replaces a previous bundle in one operation.
    xcrun swift -module-cache-path "$build/modules" packaging/macos/install-build.swift "$bundle" "$app"
}

build_dmg() {
    build_app
    mkdir "$stage/image"
    ditto "$app" "$stage/image/Фонотека.app"
    ln -s /Applications "$stage/image/Applications"
    hdiutil create -quiet -volname Фонотека -srcfolder "$stage/image" -fs HFS+ -format UDZO "$stage/Фонотека.dmg"
    sign "$stage/Фонотека.dmg"
    hdiutil verify "$stage/Фонотека.dmg"
    codesign --verify --strict "$stage/Фонотека.dmg"
}

case ${1:-} in
    components) components "${2:?Нужен путь Contents}" ;;
    app) build_app ;;
    dmg)
        build_dmg
        mv -f "$stage/Фонотека.dmg" "$dmg"
        ;;
    release)
        : "${NOTARY_PROFILE:?Укажите имя профиля notarytool из Связки ключей}"
        if [[ $identity != "Developer ID Application: "* ]]; then
            echo "Укажите точное имя сертификата Developer ID Application в SIGN_IDENTITY." >&2
            exit 1
        fi
        build_dmg
        codesign --verify --strict -R 'anchor apple generic and certificate leaf[field.1.2.840.113635.100.6.1.13] exists' "$app"
        xcrun notarytool submit "$stage/Фонотека.dmg" --keychain-profile "$NOTARY_PROFILE" --wait --output-format json > "$build/notarization.json"
        [[ $(plutil -extract status raw -o - "$build/notarization.json") == Accepted ]]
        xcrun stapler staple "$stage/Фонотека.dmg"
        xcrun stapler validate "$stage/Фонотека.dmg"
        codesign --verify --strict "$stage/Фонотека.dmg"
        spctl --assess --type open --context context:primary-signature "$stage/Фонотека.dmg"
        mv -f "$stage/Фонотека.dmg" "$dmg"
        ;;
    *) echo "build.sh {app|dmg|release|components <Contents>}" >&2; exit 2 ;;
esac
