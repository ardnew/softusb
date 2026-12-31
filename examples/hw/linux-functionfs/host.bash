#!/usr/bin/env bash
set -euo pipefail

fail() {
	printf 'ERROR: %s\n' "$*" >&2
	exit 1
}
for tool in go uname lsusb mktemp tee; do
	command -v "$tool" >/dev/null 2>&1 || fail "Install $tool before this test."
done
[[ $(uname -s) == Linux ]] || fail 'Run this independent client on a Linux USB host.'
python=${PYTHON:-python3}
command -v "$python" >/dev/null 2>&1 || fail 'Select a Python interpreter with PYTHON.'
"$python" -c 'import usb.core' || fail 'Install PyUSB and its native libusb backend.'
dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
[[ -f $dir/go.mod && -f $dir/../../../go.mod ]] || fail 'Use a complete softusb checkout.'
cd -- "$dir"
export GOTOOLCHAIN=local GOWORK=off
go mod tidy
go tool gum style --border normal 'Independent FunctionFS host test' 'Use only the dedicated vendor bulk test gadget.' 'This test writes and reads payloads from 1 to 512 bytes.'
go tool gum confirm --default=false 'Start device selection without a driver change?' || exit 0
vid=$(go tool gum input --header 'Enter the gadget vendor ID: four hexadecimal digits.')
pid=$(go tool gum input --header 'Enter the gadget product ID: four hexadecimal digits.')
[[ $vid =~ ^[[:xdigit:]]{4}$ && $pid =~ ^[[:xdigit:]]{4}$ ]] || fail 'Enter complete hexadecimal USB IDs.'
lsusb -d "$vid:$pid"
bus=$(go tool gum input --header 'Enter the exact bus number in decimal.')
address=$(go tool gum input --header 'Enter the exact device number in decimal.')
[[ $bus =~ ^[0-9]+$ && $address =~ ^[0-9]+$ ]] || fail 'Enter decimal bus and device numbers.'
printf 'Selected device: %s:%s bus=%s address=%s\n' "$vid" "$pid" "$bus" "$address"
go tool gum confirm --default=false 'Claim interface zero and test only this gadget with the stated payloads?' || exit 0
evidence=$(mktemp -d "${TMPDIR:-/tmp}/softusb-functionfs-host.XXXXXX")
evidence=$(cd -- "$evidence" && pwd -P)
trap 'printf "Evidence directory: %s\n" "$evidence"' EXIT
{
	date -u
	uname -srmo
	"$python" --version
	printf 'Bash: %s\n' "$BASH_VERSION"
	go tool gum --version
	"$python" -c 'import importlib.metadata as m; print("PyUSB", m.version("pyusb"))'
	printf 'Selected device: %s:%s bus=%s address=%s\n' "$vid" "$pid" "$bus" "$address"
} >"$evidence/environment.txt"
"$python" "$dir/host.py" --bus "$bus" --address "$address" --vendor "$vid" --product "$pid" 2>&1 | tee "$evidence/transfer.txt"
printf 'Check the native function log and the packet capture before qualification.\n'
