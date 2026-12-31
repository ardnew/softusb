#!/usr/bin/env bash
set -euo pipefail

fail() {
	printf 'ERROR: %s\n' "$*" >&2
	exit 1
}
for tool in go uname mktemp tee lsusb od cp sha256sum wc; do
	command -v "$tool" >/dev/null 2>&1 || fail "Install $tool before this test."
done
[[ $(uname -s) == Linux ]] || fail 'Run this capture guide on the Linux analysis host.'
python=${PYTHON:-python3}
packetry=${PACKETRY:-packetry-cli}
command -v "$python" >/dev/null 2>&1 || fail 'Select the analyzer Python interpreter with PYTHON.'
command -v "$packetry" >/dev/null 2>&1 || fail 'Select the Packetry program with PACKETRY.'
"$python" -c 'import usb.core; import cynthion.gateware.analyzer.top' || fail 'Install PyUSB and Cynthion in the selected Python environment.'
dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
cd -- "$dir"
export GOTOOLCHAIN=local GOWORK=off
go mod tidy
go tool gum style --border normal 'Cynthion USB 2.0 capture' 'The script reads power state. It does not change power.' 'Use Packetry for manual capture and file saving.'
go tool gum confirm --default=false 'Start this guide without changing hardware?' || exit 0
evidence=$(mktemp -d "${TMPDIR:-/tmp}/softusb-cynthion.XXXXXX")
evidence=$(cd -- "$evidence" && pwd -P)
finish() {
	printf '\nWARNING: Keep TARGET-A power off when this test ends.\n'
	printf 'The script cannot restore power. Check the physical state.\n'
	printf 'Evidence directory: %s\n' "$evidence"
}
trap finish EXIT
{
	date -u
	uname -sm
	"$python" --version
	"$packetry" --version
	"$python" -c 'import importlib.metadata as m; print("Cynthion", m.version("cynthion")); print("PyUSB", m.version("pyusb"))'
} >"$evidence/environment.txt" 2>&1
lsusb -d 1d50:615b | tee "$evidence/analyzers.txt"
bus=$(go tool gum input --header 'Enter the selected analyzer bus number in decimal.')
address=$(go tool gum input --header 'Enter the selected analyzer device number in decimal.')
[[ $bus =~ ^[0-9]+$ && $address =~ ^[0-9]+$ ]] || fail 'Enter decimal USB bus and device numbers.'
host=$(go tool gum input --header 'Identify the test host and its physical USB port.')
target=$(go tool gum input --header 'Identify the target device, USB identity, and permitted test.')
[[ -n $host && -n $target ]] || fail 'Identify both the host and the target.'
printf 'Analyzer bus: %s\nAnalyzer address: %s\nTest host: %s\nTarget and test: %s\n' "$bus" "$address" "$host" "$target" | tee "$evidence/selection.txt"
go tool gum style 'Connect CONTROL to the Linux analysis host.' 'Connect TARGET C to the test host.' 'Keep TARGET-A power off. Connect the approved target to TARGET A.' 'Use the README for the power and cable checks.'
go tool gum confirm --default=false 'Read only the selected analyzer state?' || exit 0
"$python" "$dir/power.py" "$bus" "$address" 2>&1 | tee "$evidence/power-before.txt"
go tool gum style 'WARNING: Packetry can use a saved power setting when capture starts.' 'Review the exact target and its approved power source.' 'Do not use CONTROL or AUX power for this guide.' 'Do not use a board with an unverified external-power connection.'
go tool gum confirm --default=false 'Permit manual capture and TARGET-C power for only the stated target?' || exit 0
printf 'In a second terminal, run: %q\n' "$packetry"
go tool gum style 'In Packetry, select only the stated analyzer.' 'Set all target power sources off before capture.' 'Start capture. Check that TARGET-A remains off.' 'Enable only the approved TARGET-C source when the test requires power.' 'Run the approved test on the test host.' 'Turn TARGET-A power off. Stop capture. Save the PCAPNG file.' 'Close Packetry. Keep the target power off.'
go tool gum confirm --default=false 'Is capture stopped, Packetry closed, and TARGET-A power off?' || fail 'Stop capture and restore power before you continue.'
"$python" "$dir/power.py" "$bus" "$address" 2>&1 | tee "$evidence/power-after.txt"
capture=$(go tool gum input --header 'Enter the absolute path of the saved PCAPNG file.')
[[ $capture == /* && -f $capture && -r $capture ]] || fail 'Select a readable PCAPNG file with an absolute path.'
[[ $(wc -c <"$capture") -ge 28 ]] || fail 'The PCAPNG file is too short.'
magic=$(od -An -tx1 -N4 -- "$capture")
[[ ${magic//[[:space:]]/} == 0a0d0d0a ]] || fail 'The file does not have a PCAPNG section header.'
cp -- "$capture" "$evidence/capture.pcapng"
sha256sum "$evidence/capture.pcapng" | tee "$evidence/capture.sha256"
observation=$(go tool gum input --header 'Record observed speed, transactions, capture loss, and test result.')
[[ -n $observation ]] || fail 'Record the observations before you finish.'
printf '%s\n' "$observation" >"$evidence/observations.txt"
printf 'The file header and hash were checked. Protocol qualification is not inferred.\n'
