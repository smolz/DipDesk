#!/bin/sh
# Publishes a new Mac build, which installed copies then offer to install.
# Brings in the author's newest release, tests, builds, signs, and puts it on
# the releases page of the git remote "fork". Needs Go, Apple's command line
# tools, and the gh command signed in to GitHub.
#   sh installer/mac/release.sh           do it
#   sh installer/mac/release.sh -n        stop before publishing
set -eu
cd "$(dirname "$0")/../.."
branch=macos-app
service="DipDesk update signing key" # the private key's name in the login keychain
fail() { echo "release: $*" >&2; exit 1; }

[ "$(git branch --show-current)" = $branch ] || fail "switch to $branch first: git checkout $branch"
[ -z "$(git status --porcelain)" ] || fail "there are changes that are not committed"
repo=$(git remote get-url fork | sed -e 's|.*github.com[:/]||' -e 's|\.git$||')
gh auth status >/dev/null 2>&1 || fail "sign in to GitHub first: gh auth login"
key=$(security find-generic-password -s "$service" -w 2>/dev/null) || fail "no \"$service\" in this Mac's keychain"

git fetch -q origin main 'refs/tags/v*:refs/tags/v*'
theirs=$(git describe --tags --abbrev=0 --match 'v*' origin/main)
git merge --no-edit "$theirs" || { git merge --abort; fail "$theirs clashes with the Mac changes. Nothing was changed"; }
go vet .
go test .
sh installer/mac/build-app.sh

version=$(sed -n 's/.*appVersion = "\([^"]*\)".*/\1/p' server.go)
build=$(git rev-list --count HEAD)
tag="mac-$version-$build"
zip="dist/DipDesk-$version-macOS.zip"
url="https://github.com/$repo/releases/download/$tag/$(basename "$zip")"
minos=$(plutil -extract LSMinimumSystemVersion raw -o - dist/DipDesk.app/Contents/Info.plist)
public=$(printf '%s\n' "$key" | go run ./installer/mac/sign manifest "$version" "$build" "$minos" "$url" "$zip" 2>&1 >dist/mac-update.json) || fail "$public"
grep -qF "\"${public#public }\"" update_darwin.go || fail "the key in the keychain is not the one the app trusts"

if [ "${1:-}" = -n ]; then
  echo "Ready: DipDesk $version, build $build. Not published."
  exit
fi
git -c credential.helper= -c credential.helper='!gh auth git-credential' push fork $branch
gh release create "$tag" "$zip" dist/mac-update.json --repo "$repo" --target "$(git rev-parse HEAD)" --latest \
  --title "DipDesk $version for Mac (build $build)" \
  --notes "An unofficial Mac build of DipDesk $version by myqrplife, for Apple silicon and Intel, macOS 13 or later. Not signed by a registered Apple developer: the first time, open it once, then choose Open Anyway in System Settings, Privacy & Security. After that it can update itself."
