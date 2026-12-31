#!/usr/bin/env bash

libdir="$(dirname "$(realpath -q "${0}")")"
. "${libdir}/lib.bash"

exec go tool gograph hook-guard
