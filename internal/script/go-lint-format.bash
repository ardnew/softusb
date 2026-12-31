#!/usr/bin/env bash

libdir="$(dirname "$(realpath -q "${0}")")"
. "${libdir}/lib.bash"

declare -A _tool=(
	[golangci]="go tool golangci-lint"
)

# format first to to ensure it is run even if linting fails
${_tool[golangci]} \
	fmt \
	--config="$(root)/.golangci.yml" \
	"$(root)"

exec ${_tool[golangci]} \
	run \
	--config="$(root)/.golangci.yml" \
	--output.json.path=stdout \
	--show-stats=false
