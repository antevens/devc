#!/bin/bash
#
# Run by devc in the container as the remote user: link Claude Code's session
# state directories in ~/.claude to the workspace's state volume, so sessions
# can be resumed after the container is recreated.

set -o errexit
set -o nounset
set -o pipefail

#######################################
# Link each named entry of the Claude config directory to the same entry of
# the state directory. A directory already in the config directory is moved
# to the state directory when the state directory has no files for it.
# Arguments:
#   State directory, the mount point of the state volume.
#   Claude config directory.
#   Names of the entries to link.
# Outputs:
#   Writes the entries that are not linked to stderr.
# Returns:
#   1 if an entry is not linked.
#######################################
function main() {
  local state="$1"
  local config="$2"
  shift 2
  local name target link
  local status=0

  mkdir -p "${config}"
  for name in "$@"; do
    target="${state}/${name}"
    link="${config}/${name}"
    if [[ -L "${link}" ]]; then
      if [[ "$(readlink "${link}")" == "${target}" ]]; then
        continue
      fi
    elif [[ -d "${link}" ]]; then
      if [[ -e "${target}" ]] && ! rmdir "${target}" 2>/dev/null; then
        echo "not linking ${link}: both it and ${target} have files" >&2
        status=1
        continue
      fi
      mv "${link}" "${target}"
    elif [[ -e "${link}" ]]; then
      echo "not linking ${link}: it is not a directory" >&2
      status=1
      continue
    fi
    mkdir -p "${target}"
    ln -sfn "${target}" "${link}"
  done
  return "${status}"
}

main "$@"
