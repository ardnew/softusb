#!/usr/bin/env bash
set -euo pipefail

fail() {
	printf 'ERROR: %s\n' "$*" >&2
	exit 1
}
for tool in go uname mktemp tee findmnt stat readlink id cat find wc; do
	command -v "$tool" >/dev/null 2>&1 || fail "Install $tool before this test."
done
[[ $(uname -s) == Linux ]] || fail 'Run this script on the Linux device board.'
dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
[[ -f $dir/go.mod && -f $dir/../../../go.mod ]] || fail 'Use a complete softusb checkout.'
cd -- "$dir"
export GOTOOLCHAIN=local GOWORK=off
[[ $(go env GOHOSTOS) == linux && $(go env GOOS) == linux ]] || fail 'Use native Linux Go.'
arch=$(go env GOARCH)
[[ $arch == amd64 || $arch == arm64 || $arch == arm ]] || fail 'Use an amd64, arm64, or arm Go target.'
[[ $arch == "$(go env GOHOSTARCH)" ]] || fail 'Remove the Go cross-build settings.'
version=$(go env GOVERSION)
[[ $version =~ ^go([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || fail 'Use a released Go toolchain.'
((BASH_REMATCH[1] > 1 || (BASH_REMATCH[1] == 1 && (BASH_REMATCH[2] > 27 || (BASH_REMATCH[2] == 27 && BASH_REMATCH[3] >= 3))))) || fail 'Install Go 1.27.3 or later.'
[[ -d /sys/class/udc && -d /sys/kernel/config/usb_gadget ]] || fail 'An available UDC and an existing USB configfs mount are required.'
[[ $(findmnt -n -o FSTYPE --target /sys/kernel/config/usb_gadget) == configfs ]] || fail 'Use an existing configfs mount.'
controllers=()
for controller in /sys/class/udc/*; do
	[[ -d $controller ]] && controllers+=("${controller##*/}")
done
((${#controllers[@]})) || fail 'No USB device controller is available.'
go mod tidy
go tool gum style --border normal 'Linux FunctionFS vendor bulk test' 'Use a dedicated device board with separate network access.' 'The script does not mount, bind, or remove system resources.'
go tool gum confirm --default=false 'Start this guide without changing system configuration?' || exit 0
udc=$(go tool gum choose --header 'Select the exact unused device controller.' "${controllers[@]}")
for binding in /sys/kernel/config/usb_gadget/*/UDC; do
	[[ -f $binding ]] || continue
	[[ $(<"$binding") != "$udc" ]] || fail 'This controller already has an owner. Do not remove that owner.'
done
name=$(go tool gum input --header 'Enter a new test gadget name.' --value 'softusb-hw')
[[ $name =~ ^[A-Za-z0-9_-]{1,35}$ ]] || fail 'Use 1 to 35 letters, digits, hyphens, or underscores.'
gadget="/sys/kernel/config/usb_gadget/$name"
[[ ! -e $gadget && ! -L $gadget ]] || fail 'The selected gadget name already exists.'
vid=$(go tool gum input --header 'Enter the approved four-digit hexadecimal vendor ID.')
pid=$(go tool gum input --header 'Enter the approved four-digit hexadecimal product ID.')
[[ $vid =~ ^[[:xdigit:]]{4}$ && $pid =~ ^[[:xdigit:]]{4}$ && $vid != 0000 && $pid != 0000 ]] || fail 'Use approved nonzero four-digit USB IDs.'
current=$(go tool gum input --header 'Enter the approved maximum VBUS current in milliamps: 0 to 500.')
[[ $current =~ ^[0-9]{1,3}$ ]] || fail 'Enter a decimal current value.'
current=$((10#$current))
((current <= 500 && current % 2 == 0)) || fail 'Use an even maximum current from 0 to 500 milliamps.'
profile=$(go tool gum choose --header 'Select the verified board power arrangement.' 'Self-powered: separate approved board supply' 'Bus-powered: VBUS supplies the board')
attributes=0x80
[[ $profile != Self-powered:* ]] || attributes=0xc0
[[ $attributes != 0x80 || $current -ge 2 ]] || fail 'A bus-powered profile must declare at least 2 milliamps.'
go tool gum style 'WARNING: The selected current and power attributes must match the physical board.' 'Do not connect competing supplies. Use approved power and data cables.'
go tool gum confirm --default=false 'Is this power arrangement safe for the selected board and host?' || exit 0
evidence=$(mktemp -d "${TMPDIR:-/tmp}/softusb-functionfs.XXXXXX")
evidence=$(cd -- "$evidence" && pwd -P)
mount="$evidence/functionfs"
finish() {
	printf '\nEvidence directory: %s\n' "$evidence"
	printf 'If setup started, keep the cleanup terminal open. Read README.md before teardown.\n'
}
trap finish EXIT
{
	date -u
	uname -srmo
	go version
	printf 'UDC: %s\nGadget: %s\nMount: %s\nVID:PID: %s:%s\nPower: %s\nMaximum VBUS current: %s mA\n' "$udc" "$gadget" "$mount" "$vid" "$pid" "$profile" "$current"
} >"$evidence/environment.txt"
probe="$evidence/echo"
go tool gum spin --show-output --title 'Build the native function program.' -- go build -o "$probe" . 2>&1 | tee "$evidence/build.txt"
"$probe" -full-speed-only | tee "$evidence/preflight.txt"
{
	printf 'set -eu\nGADGET=%q\nMOUNT=%q\nNAME=%q\nVID=%q\nPID=%q\nATTRIBUTES=%q\nCURRENT=%q\nUSER_ID=%q\nGROUP_ID=%q\n' "$gadget" "$mount" "$name" "$vid" "$pid" "$attributes" "$current" "$(id -u)" "$(id -g)"
	cat <<'COMMANDS'
[ ! -e "$GADGET" ]
[ ! -L "$GADGET" ]
[ ! -e "$MOUNT" ]
[ ! -L "$MOUNT" ]
mkdir "$GADGET"
printf '0x%s\n' "$VID" >"$GADGET/idVendor"
printf '0x%s\n' "$PID" >"$GADGET/idProduct"
printf '0x0200\n' >"$GADGET/bcdUSB"
printf '0x0100\n' >"$GADGET/bcdDevice"
printf 'full-speed\n' >"$GADGET/max_speed"
mkdir "$GADGET/strings/0x409"
printf 'softusb\n' >"$GADGET/strings/0x409/manufacturer"
printf 'FunctionFS test\n' >"$GADGET/strings/0x409/product"
printf '%s\n' "$NAME" >"$GADGET/strings/0x409/serialnumber"
mkdir "$GADGET/configs/c.1"
printf '%s\n' "$ATTRIBUTES" >"$GADGET/configs/c.1/bmAttributes"
printf '%s\n' "$CURRENT" >"$GADGET/configs/c.1/MaxPower"
mkdir "$GADGET/functions/ffs.$NAME"
mkdir "$MOUNT"
mount -t functionfs -o "nosuid,nodev,uid=$USER_ID,gid=$GROUP_ID" "$NAME" "$MOUNT"
COMMANDS
} >"$evidence/setup.txt"
bash -n "$evidence/setup.txt"
printf 'Setup commands: %s/setup.txt\n' "$evidence"
go tool gum style 'Read the setup commands and the README.' 'In a second terminal, obtain approved privileges and execute these exact commands.' 'Do not use a controller or gadget that another test owns.'
go tool gum confirm --default=false 'Did the approved setup finish without an error?' || exit 0
[[ -d $gadget && ! -L $gadget && -d $gadget/functions/ffs.$name ]] || fail 'The selected test gadget is not present.'
[[ -z $(<"$gadget/UDC") ]] || fail 'Keep the test gadget unbound before registration.'
[[ $(findmnt -n -o FSTYPE --mountpoint "$mount") == functionfs ]] || fail 'The selected path is not a FunctionFS mount.'
identity=$(stat -c '%d:%i' -- "$gadget")
mount_id=$(findmnt -n -o ID --mountpoint "$mount")
[[ $mount_id =~ ^[0-9]+$ ]] || fail 'Use one FunctionFS mount. Do not use stacked mounts.'
{
	printf 'set -eu\nGADGET=%q\nUDC=%q\nNAME=%q\nIDENTITY=%q\n' "$gadget" "$udc" "$name" "$identity"
	cat <<'COMMANDS'
[ "$(stat -c '%d:%i' "$GADGET")" = "$IDENTITY" ]
[ "$(find "$GADGET/functions" -mindepth 1 -maxdepth 1 -type d | wc -l)" -eq 1 ]
[ "$(find "$GADGET/configs" -mindepth 1 -maxdepth 1 -type d | wc -l)" -eq 1 ]
[ "$(find "$GADGET/configs/c.1" -maxdepth 1 -type l | wc -l)" -eq 0 ]
[ -z "$(cat "$GADGET/UDC")" ]
READY="$GADGET/functions/ffs.$NAME/ready"
if [ -e "$READY" ]; then
    [ "$(cat "$READY")" = 1 ]
fi
ln -s "$GADGET/functions/ffs.$NAME" "$GADGET/configs/c.1/ffs.$NAME"
printf '%s\n' "$UDC" >"$GADGET/UDC"
COMMANDS
} >"$evidence/bind.txt"
{
	printf 'set -eu\nGADGET=%q\nUDC=%q\nNAME=%q\nIDENTITY=%q\n' "$gadget" "$udc" "$name" "$identity"
	cat <<'COMMANDS'
[ "$(stat -c '%d:%i' "$GADGET")" = "$IDENTITY" ]
[ "$(find "$GADGET/functions" -mindepth 1 -maxdepth 1 -type d | wc -l)" -eq 1 ]
[ "$(find "$GADGET/configs" -mindepth 1 -maxdepth 1 -type d | wc -l)" -eq 1 ]
[ "$(find "$GADGET/configs/c.1" -maxdepth 1 -type l | wc -l)" -eq 1 ]
[ "$(readlink -e "$GADGET/configs/c.1/ffs.$NAME")" = "$GADGET/functions/ffs.$NAME" ]
[ "$(cat "$GADGET/UDC")" = "$UDC" ]
printf '\n' >"$GADGET/UDC"
COMMANDS
} >"$evidence/unbind.txt"
{
	printf 'set -eu\nGADGET=%q\nMOUNT=%q\nNAME=%q\nIDENTITY=%q\nMOUNT_ID=%q\n' "$gadget" "$mount" "$name" "$identity" "$mount_id"
	cat <<'COMMANDS'
[ "$(stat -c '%d:%i' "$GADGET")" = "$IDENTITY" ]
[ -z "$(cat "$GADGET/UDC")" ]
[ "$(findmnt -n -o ID --mountpoint "$MOUNT")" = "$MOUNT_ID" ]
[ "$(find "$GADGET/functions" -mindepth 1 -maxdepth 1 -type d | wc -l)" -eq 1 ]
[ "$(find "$GADGET/configs" -mindepth 1 -maxdepth 1 -type d | wc -l)" -eq 1 ]
[ "$(find "$GADGET/configs/c.1" -maxdepth 1 -type l | wc -l)" -eq 1 ]
[ "$(readlink -e "$GADGET/configs/c.1/ffs.$NAME")" = "$GADGET/functions/ffs.$NAME" ]
rm "$GADGET/configs/c.1/ffs.$NAME"
umount "$MOUNT"
rmdir "$MOUNT"
rmdir "$GADGET/functions/ffs.$NAME"
rmdir "$GADGET/configs/c.1"
rmdir "$GADGET/strings/0x409"
rmdir "$GADGET"
COMMANDS
} >"$evidence/cleanup.txt"
for commands in "$evidence/bind.txt" "$evidence/unbind.txt" "$evidence/cleanup.txt"; do
	bash -n "$commands"
done
go tool gum style 'The next command registers descriptors and serves the selected function.' 'Wait for the registration message before the bind step.' 'In the second terminal, review and execute bind.txt.' 'After the host test, execute unbind.txt in that terminal.' 'Do not stop the function program before unbinding.'
printf 'Bind commands: %s/bind.txt\nUnbind commands: %s/unbind.txt\nCleanup commands: %s/cleanup.txt\n' "$evidence" "$evidence" "$evidence"
go tool gum confirm --default=false 'Register descriptors and serve only this selected FunctionFS mount?' || exit 0
"$probe" -full-speed-only -mount "$mount" 2>&1 | tee "$evidence/function.txt"
go tool gum style 'The function program ended. Check that the gadget is unbound.' 'Review cleanup.txt. Execute it in the second terminal.'
go tool gum confirm --default=false 'Did cleanup finish without an error?' || fail 'Keep the evidence and record the remaining resources.'
[[ ! -e $gadget && ! -e $mount ]] || fail 'Selected test resources remain. Do not claim successful teardown.'
observation=$(go tool gum input --header 'Record host results, echo data, disconnect behavior, and capture loss.')
[[ -n $observation ]] || fail 'Record the observations before you finish.'
printf '%s\n' "$observation" >"$evidence/observations.txt"
printf 'The procedure ended. Only recorded observations are qualification evidence.\n'
