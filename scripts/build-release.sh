#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
version="${1:-}"
out="${2:-dist}"
if [[ ! "$version" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo "Usage: bash scripts/build-release.sh v0.1.3 [output-dir]" >&2
  exit 1
fi
checkout_status="$(git status --porcelain --untracked-files=all)"
if [[ -n "$checkout_status" ]]; then
  echo "Build releases from a clean Git checkout." >&2
  exit 1
fi

export LC_ALL=C TZ=UTC
export GOENV=off GOWORK=off GOFLAGS= GOEXPERIMENT= GOFIPS140=off
export CGO_ENABLED=0 GOAMD64=v1 GOARM64=v8.0
unset GOOS GOARCH
expected_go="go$(cat .go-version)"
actual_go="$(go env GOVERSION)"
if [[ "$actual_go" != "$expected_go" ]]; then
  printf 'Release builds require %s, found %s.\n' "$expected_go" "$actual_go" >&2
  exit 1
fi
export SOURCE_DATE_EPOCH
SOURCE_DATE_EPOCH="$(git log -1 --format=%ct)"
host="$(go env GOHOSTOS)/$(go env GOHOSTARCH)"

mkdir -p "$out"
if [[ -n "$(ls -A "$out")" ]]; then
  printf 'Release output directory must be empty: %s\n' "$out" >&2
  exit 1
fi
staging="$(mktemp -d)"
trap 'rm -rf -- "$staging"' EXIT
# Native Go needs a drive-qualified staging path when invoked from Git Bash.
if command -v cygpath >/dev/null 2>&1; then
  staging="$(cygpath -m "$staging")"
fi

cp LICENSE README.md THIRD_PARTY_NOTICES.txt "$staging/"
go mod download
go mod verify
doublestar="$(go list -mod=readonly -m -f '{{.Dir}}' github.com/bmatcuk/doublestar/v4)"
pflag="$(go list -mod=readonly -m -f '{{.Dir}}' github.com/spf13/pflag)"
go_root="$(go env GOROOT)"
go_net="$go_root/src/vendor/golang.org/x/net"
append_notice() {
  printf '\n\n--- %s ---\n\n' "$1"
  cat "$2"
}
{
  append_notice "github.com/bmatcuk/doublestar/v4 LICENSE" "$doublestar/LICENSE"
  append_notice "github.com/spf13/pflag LICENSE" "$pflag/LICENSE"
  append_notice "Go standard library and runtime LICENSE" "$go_root/LICENSE"
  append_notice "Go standard library and runtime PATENTS" "$go_root/PATENTS"
  append_notice "golang.org/x/net LICENSE" "$go_net/LICENSE"
  append_notice "golang.org/x/net PATENTS" "$go_net/PATENTS"
} >> "$staging/THIRD_PARTY_NOTICES.txt"

archiver="$staging/releasearchive"
if [[ "$host" == windows/* ]]; then
  archiver+=.exe
fi
go build -mod=readonly -trimpath -o "$archiver" ./tools/releasearchive
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    binary=asar
    suffix=tar.gz
    if [[ "$os" == windows ]]; then
      binary=asar.exe
      suffix=zip
    fi
    GOOS="$os" GOARCH="$arch" go build -mod=readonly -trimpath -buildvcs=true \
      -ldflags="-s -w -X main.version=$version" -o "$staging/$binary" ./cmd/asar
    if [[ "$os/$arch" == "$host" ]]; then
      test "$("$staging/$binary" --version)" = "$version"
    fi
    "$archiver" "$staging" "$out/asar-$version-$os-$arch.$suffix" "$binary"
  done
done

cd -- "$out"
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum --binary asar-*.tar.gz asar-*.zip > SHA256SUMS.txt
  sha256sum --check SHA256SUMS.txt
else
  shasum -a 256 --binary asar-*.tar.gz asar-*.zip > SHA256SUMS.txt
  shasum -a 256 --check SHA256SUMS.txt
fi
