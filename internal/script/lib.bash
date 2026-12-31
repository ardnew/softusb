#!/usr/bin/env bash
# Utility functions for internal scripts.

set -euo pipefail

# Print each command when the caller sets "DEBUG=true" before it sources this file.
[[ ${DEBUG:-} != true ]] || set -x

# Print Bash-formatted variable declarations for each "key=value" argument.
# Copy all other arguments to an output array named "args".
kwargs() {
	local args=()
	for arg; do
		if [[ ${arg} =~ ^[[:alpha:]_][[:alnum:]_]*= ]]; then
			eval "local ${arg}"
			declare -p "${arg%%=*}"
		else
			args+=("$arg")
		fi
	done
	declare -p args # always declared, even if empty
}

# Print a message to standard error and exit with the specified code.
# Set "status=code" to change the default exit code of 1.
die() {
	. <(kwargs "${@}")

	echo "${args[@]}" >&2
	exit ${exit:-${code:-${status:- 1}}}
}

# Print the root directory of the Git repository.
root() { git rev-parse --show-toplevel; }

# Each script changes to the Git repository root after it sources this file.
# Use "popd" to return to the calling directory.
pushd "$(root)" &>/dev/null ||
	die status=1 "failed to change directory: $(root)"
