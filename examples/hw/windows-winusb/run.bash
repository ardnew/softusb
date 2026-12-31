#!/usr/bin/env bash
set -euo pipefail

fail() {
	printf 'ERROR: %s\n' "$*" >&2
	exit 1
}
case $(uname -s) in
MINGW* | MSYS* | CYGWIN*) ;;
*) fail 'Run this script in Git Bash on Windows. Do not use WSL.' ;;
esac
for tool in go uname mktemp tee powershell.exe; do
	command -v "$tool" >/dev/null 2>&1 || fail "Install $tool before this test."
done
windows=$(
	powershell.exe -NoProfile -NonInteractive -Command - <<'POWERSHELL'
$os = Get-CimInstance Win32_OperatingSystem
if ($os.ProductType -ne 1 -or [int]$os.BuildNumber -lt 22000) { exit 1 }
$os.Caption
$os.Version
$os.OSArchitecture
POWERSHELL
) || fail 'Use Windows 11. Record the OS version if its inventory fails.'
dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
[[ -f $dir/go.mod && -f $dir/../../../go.mod ]] || fail 'Use a complete softusb checkout.'
cd -- "$dir"
export GOTOOLCHAIN=local GOWORK=off
[[ $(go env GOHOSTOS) == windows && $(go env GOOS) == windows ]] || fail 'Use native Windows Go.'
arch=$(go env GOARCH)
[[ $arch == amd64 || $arch == arm64 ]] || fail 'Use an amd64 or arm64 Go target.'
[[ $arch == "$(go env GOHOSTARCH)" ]] || fail 'Remove the Go cross-build settings.'
version=$(go env GOVERSION)
[[ $version =~ ^go([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || fail 'Use a released Go toolchain.'
((BASH_REMATCH[1] > 1 || (BASH_REMATCH[1] == 1 && (BASH_REMATCH[2] > 27 || (BASH_REMATCH[2] == 27 && BASH_REMATCH[3] >= 3))))) || fail 'Install Go 1.27.3 or later.'
go mod tidy
go tool gum style --border normal 'Windows WinUSB access' 'This test opens and closes one approved device.' 'It does not change a driver or claim an interface.'
go tool gum confirm --default=false 'Start this test?' || exit 0
evidence=$(mktemp -d "${TMPDIR:-/tmp}/softusb-winusb.XXXXXX")
evidence=$(cd -- "$evidence" && pwd -P)
trap 'printf "Evidence directory: %s\n" "$evidence"' EXIT
{
	date -u
	uname -sm
	printf '%s\n' "$windows"
	printf 'Bash: %s\n' "$BASH_VERSION"
	go tool gum --version
	go version
	go env GOHOSTOS GOHOSTARCH GOOS GOARCH
} >"$evidence/environment.txt"
probe="$evidence/open-device.exe"
go tool gum spin --show-output --title 'Build the native test program.' -- go build -o "$probe" . 2>&1 | tee "$evidence/build.txt"
go version -m "$probe" >"$evidence/build-info.txt"

guid=$(go tool gum input --header 'Enter the approved interface GUID.' --placeholder '{xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx}')
[[ $guid =~ ^\{?[[:xdigit:]]{8}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{12}\}?$ ]] || fail 'Enter a complete interface GUID.'
printf 'Interface GUID: %s\nOperation: discovery only\n' "$guid" | tee "$evidence/selection.txt"
go tool gum confirm --default=false 'Discover devices under this GUID?' || exit 0
MSYS2_ARG_CONV_EXCL='*' "$probe" "$guid" 2>&1 | tee "$evidence/discovery.txt"
path=$(go tool gum input --header 'Enter the exact device-interface path from this list.')
[[ $path == "\\\\?\\"* && $path != *$'\n'* && $path != *$'\r'* ]] || fail 'Enter one complete Windows device-interface path.'
printf 'Selected path: %s\nOperation: native open and close; no interface claim\n' "$path" | tee -a "$evidence/selection.txt"
go tool gum confirm --default=false 'Open and close only this selected device?' || exit 0
MSYS2_ARG_CONV_EXCL='*' "$probe" "$guid" "$path" 2>&1 | tee "$evidence/access.txt"
go tool gum style 'Read the native result. Check the selected device identity.'
observation=$(go tool gum input --header 'Record the observed result. Do not infer untested behavior.')
printf '%s\n' "$observation" >"$evidence/observations.txt"
printf 'The access command ended. Other qualification tests remain open.\n'
