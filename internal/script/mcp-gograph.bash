#!/usr/bin/env bash

libdir="$(dirname "$(realpath -q "${0}")")"
. "${libdir}/lib.bash"

go tool gograph build . &>/dev/null
exec go tool gograph mcp .
