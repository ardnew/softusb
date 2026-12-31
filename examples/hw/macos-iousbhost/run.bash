#!/usr/bin/env bash
set -euo pipefail

fail() {
	printf 'ERROR: %s\n' "$*" >&2
	exit 1
}
[[ $(uname -s) == Darwin ]] || fail 'Run this script on macOS.'
for tool in go uname sw_vers xcrun ioreg mktemp tee; do
	command -v "$tool" >/dev/null 2>&1 || fail "Install $tool before this test."
done
os_version=$(sw_vers -productVersion)
[[ ${os_version%%.*} =~ ^[0-9]+$ ]] || fail 'Read the macOS version before this test.'
((${os_version%%.*} >= 14)) || fail 'Use macOS 14 or later.'
dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
[[ -f $dir/go.mod && -f $dir/../../../go.mod ]] || fail 'Use a complete softusb checkout.'
cd -- "$dir"
export GOTOOLCHAIN=local GOWORK=off
[[ $(go env GOHOSTOS) == darwin && $(go env GOOS) == darwin ]] || fail 'Use native macOS Go.'
arch=$(go env GOARCH)
[[ $arch == amd64 || $arch == arm64 ]] || fail 'Use an amd64 or arm64 Go target.'
[[ $arch == "$(go env GOHOSTARCH)" ]] || fail 'Remove the Go cross-build settings.'
version=$(go env GOVERSION)
[[ $version =~ ^go([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || fail 'Use a released Go toolchain.'
((BASH_REMATCH[1] > 1 || (BASH_REMATCH[1] == 1 && (BASH_REMATCH[2] > 27 || (BASH_REMATCH[2] == 27 && BASH_REMATCH[3] >= 3))))) || fail 'Install Go 1.27.3 or later.'
sdk=$(xcrun --sdk macosx --show-sdk-path)
sdk_version=$(xcrun --sdk macosx --show-sdk-version)
clang=$(xcrun --sdk macosx --find clang)
[[ -d $sdk && -x $clang ]] || fail 'Select a complete macOS SDK and Clang installation.'
go mod tidy
go tool gum style --border normal 'macOS IOUSBHost access' 'This test opens and closes one approved device.' 'It does not capture an interface.'
go tool gum confirm --default=false 'Start this test?' || exit 0
evidence=$(mktemp -d "${TMPDIR:-/tmp}/softusb-iousbhost.XXXXXX")
evidence=$(cd -- "$evidence" && pwd -P)
trap 'printf "Evidence directory: %s\n" "$evidence"' EXIT
{
	date -u
	sw_vers
	uname -sm
	printf 'Bash: %s\n' "$BASH_VERSION"
	go tool gum --version
	go version
	go env GOHOSTOS GOHOSTARCH GOOS GOARCH
	printf 'SDK: %s\nSDK version: %s\nClang: %s\n' "$sdk" "$sdk_version" "$clang"
	"$clang" --version
} >"$evidence/environment.txt"
probe="$evidence/open-device"
go tool gum spin --show-output --title 'Build the native test program.' -- env CGO_ENABLED=1 CC=clang PATH="${clang%/*}:$PATH" SDKROOT="$sdk" go build -o "$probe" . 2>&1 | tee "$evidence/build.txt"
go version -m "$probe" >"$evidence/build-info.txt"

go tool gum confirm --default=false 'List USB registry IDs and device information?' || exit 0
"$probe" 2>&1 | tee "$evidence/discovery.txt"
ioreg -p IOUSB -l -w0 | tee "$evidence/ioreg.txt"
registry_id=$(go tool gum input --header 'Enter the exact decimal registry ID for the approved device.')
[[ $registry_id =~ ^[1-9][0-9]*$ ]] || fail 'Enter a positive decimal registry ID.'
description=$(go tool gum input --header 'Describe the approved device and its physical port.')
[[ -n $description ]] || fail 'Identify the device before access.'
printf 'Registry ID: %s\nDevice: %s\nOperation: open, read active configuration, and close\n' "$registry_id" "$description" | tee "$evidence/selection.txt"
go tool gum confirm --default=false 'Open only this selected device without interface capture?' || exit 0
"$probe" -open "$registry_id" 2>&1 | tee "$evidence/access.txt"
go tool gum style 'Read the native result. Check the selected device identity.'
observation=$(go tool gum input --header 'Record the observed result. Do not infer untested behavior.')
printf '%s\n' "$observation" >"$evidence/observations.txt"
printf 'The access command ended. Other qualification tests remain open.\n'
