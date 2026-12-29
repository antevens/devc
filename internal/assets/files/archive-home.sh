#!/bin/bash
#
# Run by devc in the container: write a tar archive of the entries of a
# directory that exist to stdout, without following symlinks, leaving out
# excluded paths.

set -o errexit
set -o nounset
set -o pipefail

shopt -s dotglob nullglob

# Paths left out of the archive, relative to the directory.
declare -a excluded=()
# Paths archived, relative to the directory.
declare -a members=()

#######################################
# Report whether a path is excluded.
# Globals:
#   excluded
# Arguments:
#   The path, relative to the directory.
# Returns:
#   0 if the path is excluded, 1 otherwise.
#######################################
function is_excluded() {
  local x
  for x in "${excluded[@]}"; do
    if [[ "${x}" == "$1" ]]; then
      return 0
    fi
  done
  return 1
}

#######################################
# Report whether an excluded path is inside a path.
# Globals:
#   excluded
# Arguments:
#   The path, relative to the directory.
# Returns:
#   0 if an excluded path is inside it, 1 otherwise.
#######################################
function holds_excluded() {
  local x
  for x in "${excluded[@]}"; do
    if [[ "${x}" == "$1/"* ]]; then
      return 0
    fi
  done
  return 1
}

#######################################
# Add a path that exists and is not excluded to the members, or the entries
# of a directory, not a symlink, holding an excluded path.
# Globals:
#   members
# Arguments:
#   The directory.
#   The path, relative to it.
#######################################
function add() {
  local dir="$1"
  local entry="$2"
  local child

  if [[ ! -e "${dir}/${entry}" && ! -L "${dir}/${entry}" ]] \
    || is_excluded "${entry}"; then
    return 0
  fi
  if [[ -d "${dir}/${entry}" && ! -L "${dir}/${entry}" ]] \
    && holds_excluded "${entry}"; then
    for child in "${dir}/${entry}"/*; do
      add "${dir}" "${entry}/${child##*/}"
    done
    return 0
  fi
  members+=("${entry}")
}

#######################################
# Archive the entries of a directory that exist.
# Globals:
#   excluded
#   members
# Arguments:
#   -x and a path to leave out, relative to the directory, repeatable.
#   The directory, then the entries, relative to it.
# Outputs:
#   The tar archive, nothing when no entry exists.
#######################################
function main() {
  local opt entry

  while getopts 'x:' opt; do
    case "${opt}" in
      x) excluded+=("${OPTARG}") ;;
      *) return 2 ;;
    esac
  done
  shift $((OPTIND - 1))
  local dir="$1"
  shift

  for entry in "$@"; do
    add "${dir}" "${entry}"
  done
  if ((${#members[@]} == 0)); then
    return 0
  fi
  exec tar -c -f - -C "${dir}" -- "${members[@]}"
}

main "$@"
