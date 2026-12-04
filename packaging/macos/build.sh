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

# Extract only from the verified archive. Concurrent builds use separate staging directories.
sdk="$stage/sparkle"
sparkle_account=com.kettary.media-search
bundle="$stage/Фонотека.app"
prepare_sparkle() {
    local version=2.10.1
    local expected=1a856d2a9edb8e628de88121d7be04cf0e2167f8641650b78fca00b14244cf27
    local archive="$build/Sparkle-$version.tar.xz"
    if [[ ! -f $archive ]]; then
        /usr/bin/curl --fail --location --proto '=https' --proto-redir '=https' --retry 2 \
            -o "$stage/download" "https://github.com/sparkle-project/Sparkle/releases/download/$version/Sparkle-$version.tar.xz"
        archive="$stage/download"
    fi
    if [[ $(shasum -a 256 "$archive" | cut -d ' ' -f 1) != "$expected" ]]; then
        echo "Архив Sparkle не прошёл проверку SHA-256: $archive" >&2
        exit 1
    fi
    if [[ $archive == "$stage/download" ]]; then
        mv -f "$archive" "$build/Sparkle-$version.tar.xz"
        archive="$build/Sparkle-$version.tar.xz"
    fi
    mkdir "$sdk"
    tar -xf "$archive" -C "$sdk" ./Sparkle.framework ./bin ./LICENSE
}

sign() {
    local options=(--force --sign "$identity")
    if [[ $identity == "-" ]]; then options+=(--timestamp=none); else options+=(--timestamp); fi
    if [[ $1 != *.dmg ]]; then options+=(--options runtime); fi
    /usr/bin/codesign "${options[@]}" "${@:2}" "$1"
}

components() {
    local contents=$1
    local framework="$contents/Frameworks/Sparkle.framework"
    mkdir -p "$contents/Frameworks" "$contents/Resources" "$contents/MacOS"
    # Preserve Sparkle's signed, versioned framework layout and its helper applications.
    ditto "$sdk/Sparkle.framework" "$stage/Sparkle.framework"
    if [[ $identity != "-" ]]; then
        local embedded="$stage/Sparkle.framework/Versions/B"
        sign "$embedded/XPCServices/Installer.xpc"
        sign "$embedded/XPCServices/Downloader.xpc" --preserve-metadata=entitlements
        sign "$embedded/Autoupdate"
        sign "$embedded/Updater.app"
        sign "$stage/Sparkle.framework"
    fi
    xcrun swift -module-cache-path "$build/modules" packaging/macos/install-build.swift "$stage/Sparkle.framework" "$framework"
    install -m 644 "$sdk/LICENSE" "$contents/Resources/Sparkle-LICENSE"
    local gobin=${GO_BIN:-go}
    if ! command -v "$gobin" >/dev/null && [[ -x /opt/homebrew/bin/go ]]; then gobin=/opt/homebrew/bin/go; fi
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
    components "$bundle/Contents"
    xcrun swiftc -target arm64-apple-macos14.0 -parse-as-library -O -module-cache-path "$build/modules" \
        -F "$bundle/Contents/Frameworks" -framework Sparkle -Xlinker -rpath -Xlinker @executable_path/../Frameworks \
        native/*.swift -o "$bundle/Contents/MacOS/Phonoteka"
    cp native/Info.plist "$bundle/Contents/Info.plist"
    plutil -lint "$bundle/Contents/Info.plist"
    if [[ $identity == "-" ]]; then
        # Ad-hoc code has no Team ID. Allow exactly the pinned arm64 Sparkle binary.
        sign "$bundle" --entitlements packaging/macos/adhoc.entitlements --enforce-constraint-validity \
            --library-constraint packaging/macos/sparkle-library.coderequirement
    else
        sign "$bundle"
    fi
    codesign --verify --deep --strict "$bundle"
}

install_app() {
    # Both paths are on the same volume. Foundation replaces a previous bundle in one operation.
    xcrun swift -module-cache-path "$build/modules" packaging/macos/install-build.swift "$bundle" "$app"
}

build_dmg() {
    build_app
    mkdir "$stage/image"
    ditto "$bundle" "$stage/image/Фонотека.app"
    ln -s /Applications "$stage/image/Applications"
    hdiutil create -quiet -volname Фонотека -srcfolder "$stage/image" -fs HFS+ -format UDZO "$stage/Фонотека.dmg"
    sign "$stage/Фонотека.dmg"
    hdiutil verify "$stage/Фонотека.dmg"
    codesign --verify --strict "$stage/Фонотека.dmg"
}

prepare_sparkle
case ${1:-} in
    components) components "${2:?Нужен путь Contents}" ;;
    app) build_app; install_app ;;
    dmg)
        build_dmg
        install_app
        mv -f "$stage/Фонотека.dmg" "$dmg"
        ;;
    update-key) "$sdk/bin/generate_keys" --account "$sparkle_account" ;;
    update|release)
        if [[ $1 == release ]]; then
            : "${NOTARY_PROFILE:?Укажите имя профиля notarytool из Связки ключей}"
            if [[ $identity != "Developer ID Application: "* ]]; then
                echo "Укажите точное имя сертификата Developer ID Application в SIGN_IDENTITY." >&2
                exit 1
            fi
        fi

        # A normal release can look up an existing key, never provision a new one.
        if ! public_key=$("$sdk/bin/generate_keys" --account "$sparkle_account" -p); then
            echo "Не удалось получить открытый ключ $sparkle_account из Связки ключей издателя." >&2
            exit 1
        fi
        if [[ ! $public_key =~ ^[A-Za-z0-9+/]{43}=$ || $public_key != "$(plutil -extract SUPublicEDKey raw native/Info.plist)" ]]; then
            echo "Открытый ключ выпуска отличается от SUPublicEDKey в native/Info.plist." >&2
            exit 1
        fi
        build_dmg
        if [[ $(plutil -extract SUPublicEDKey raw "$bundle/Contents/Info.plist") != "$public_key" ]]; then
            echo "В собранном приложении другой ключ обновлений." >&2
            exit 1
        fi
        if [[ $1 == release ]]; then
            codesign --verify --strict -R 'anchor apple generic and certificate leaf[field.1.2.840.113635.100.6.1.13] exists' "$bundle"
            xcrun notarytool submit "$stage/Фонотека.dmg" --keychain-profile "$NOTARY_PROFILE" --wait --output-format json > "$build/notarization.json"
            [[ $(plutil -extract status raw -o - "$build/notarization.json") == Accepted ]]
            xcrun stapler staple "$stage/Фонотека.dmg"
            xcrun stapler validate "$stage/Фонотека.dmg"
            codesign --verify --strict "$stage/Фонотека.dmg"
            spctl --assess --type open --context context:primary-signature "$stage/Фонотека.dmg"
        fi
        version=$(plutil -extract CFBundleShortVersionString raw "$bundle/Contents/Info.plist")
        [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
        tag="v$version-macos"
        asset="Phonoteka-$version-arm64.dmg"
        mkdir -p "$stage/release" "$root/dist/releases"
        ln "$stage/Фонотека.dmg" "$stage/release/$asset"
        url_prefix="https://github.com/kettarry/phonoteka/releases/download/$tag/"
        "$sdk/bin/generate_appcast" --account "$sparkle_account" --maximum-deltas 0 \
            --download-url-prefix "$url_prefix" -o "$stage/release/appcast.xml" "$stage/release"
        feed="$stage/release/appcast.xml"
        "$sdk/bin/sign_update" --account "$sparkle_account" --verify "$feed"
        archive_url=$(xmllint --xpath 'string(/rss/channel/item/enclosure/@url)' "$feed")
        feed_build=$(xmllint --xpath 'string(/rss/channel/item/*[local-name()="version"])' "$feed")
        if [[ $archive_url != "$url_prefix$asset" || $feed_build != "$(plutil -extract CFBundleVersion raw "$bundle/Contents/Info.plist")" ]]; then
            echo "Лента не соответствует образу и номеру сборки." >&2
            exit 1
        fi
        signature=$(xmllint --xpath 'string(/rss/channel/item/enclosure/@*[local-name()="edSignature"])' "$feed")
        "$sdk/bin/sign_update" --account "$sparkle_account" --verify "$stage/release/$asset" "$signature"

        install_app
        mv -f "$stage/Фонотека.dmg" "$dmg"
        xcrun swift -module-cache-path "$build/modules" packaging/macos/install-build.swift "$stage/release" "$root/dist/releases/$tag"
        echo "Файлы для GitHub Release: dist/releases/$tag/$asset и dist/releases/$tag/appcast.xml"
        ;;
    *) echo "build.sh {app|dmg|update|release|update-key|components <Contents>}" >&2; exit 2 ;;
esac
