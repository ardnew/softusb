#!/usr/bin/env bash

libdir="$(dirname "$(realpath -q "${0}")")"
. "${libdir}/lib.bash"

pushd internal/tools &>/dev/null ||
	die status=1 "failed to change directory: $(root)/internal/tools"

mode='-t' # non-interactive: echo each command before executing it

if [[ -t 0 ]]; then # interactive terminal
	echo "╭──────────────────────────────────────────────╮"
	echo "│ Respond 'y' to upgrade tool, or 'n' to skip. │"
	echo "╰──────────────────────────────────────────────╯"
	mode='-p' # interactive: prompt for each command before executing it
fi

go list -json tool | jq -r '.ImportPath' | sort -u |
	xargs ${mode} -I{} go get -tool {}@latest
