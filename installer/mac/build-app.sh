#!/bin/sh
# Builds DipDesk.app, for Apple silicon and Intel, and its zip into dist/.
# Needs Go and Apple's command line tools (xcode-select --install).
#   sh installer/mac/build-app.sh
set -eu
umask 022
here=$(cd "$(dirname "$0")" && pwd); root=$(cd "$here/../.." && pwd); cd "$root"
version=$(sed -n 's/.*appVersion = "\([^"]*\)".*/\1/p' server.go)
build=$(git rev-list --count HEAD) # goes up with every commit: the app compares it to find newer builds
export CGO_ENABLED=1 GOOS=darwin MACOSX_DEPLOYMENT_TARGET=13.0
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
app="$tmp/DipDesk.app"
mkdir -p dist "$app/Contents/MacOS" "$app/Contents/Resources"
for arch in arm64 amd64; do
  case $arch in amd64) clang=x86_64;; *) clang=$arch;; esac
  GOARCH=$arch CC="clang -arch $clang" go build -trimpath -ldflags "-s -w ${DIPDESK_LDFLAGS:-}" -o "$tmp/$arch" .
done
lipo -create -output "$app/Contents/MacOS/DipDesk" "$tmp/arm64" "$tmp/amd64"
sed -e "s/@VERSION@/$version/" -e "s/@BUILD@/$build/" "$here/Info.plist" > "$app/Contents/Info.plist"
cp "$here/dipdesk.icns" "$app/Contents/Resources/"
cp LICENSE docs/DipDesk-User-Guide.pdf "$app/Contents/Resources/"
# "-" signs it for running only, with no Apple developer account behind it
codesign --force --options runtime --sign "${DIPDESK_SIGN:--}" "$app"
codesign --verify --strict "$app"
rm -rf dist/DipDesk.app "dist/DipDesk-$version-macOS.zip"
ditto "$app" dist/DipDesk.app
ditto -c -k --keepParent "$app" "dist/DipDesk-$version-macOS.zip"
echo "dist/DipDesk.app and dist/DipDesk-$version-macOS.zip"
