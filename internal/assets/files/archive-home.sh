#!/bin/bash
#
# Run by devc in the container: write a tar archive of the entries of a
# directory that exist to stdout, without following symlinks.

set -o errexit
set -o nounset
set -o pipefail

#######################################
# Archive the entries of a directory that exist.
# Arguments:
#   The directory, then the entries, relative to it.
# Outputs:
#   The tar archive, nothing when no entry exists.
#######################################
function main() {
  local dir="$1"
  shift
  local -a entries=()
  local entry

  for entry in "$@"; do
    if [[ -e "${dir}/${entry}" || -L "${dir}/${entry}" ]]; then
      entries+=("${entry}")
    fi
  done
  if ((${#entries[@]} == 0)); then
    return 0
  fi
  exec tar -c -f - -C "${dir}" -- "${entries[@]}"
}

main "$@"
