# shellcheck shell=bash
#
# Installed by devc in /etc/profile.d: export the session environment, load
# the host's bash history, and run claude with the user's settings and
# instructions taking precedence over the project's.

if [ -r /opt/devc/env ]; then
  # shellcheck source=/dev/null
  . /opt/devc/env
fi

[ -n "${BASH_VERSION:-}" ] || return 0

# DEVC_HISTORY_SEED is a copy of the host's ~/.bash_history. It is read at
# the first prompt: after the rc files have set HISTSIZE, and before any
# command is recorded, so `history -a` writes only commands typed here.
if [[ $- == *i* && -n "${DEVC_HISTORY_SEED:-}" \
  && -r "${DEVC_HISTORY_SEED}" ]]; then
  #######################################
  # Read the host history seed at the first prompt; later prompts do
  # nothing. The hook stays in PROMPT_COMMAND, however rc files joined
  # their commands to it.
  # Globals:
  #   DEVC_HISTORY_SEED
  #   __devc_history_seeded
  #######################################
  function __devc_history_seed() {
    [[ -z "${__devc_history_seeded:-}" ]] || return 0
    __devc_history_seeded=1
    history -r "${DEVC_HISTORY_SEED}"
  }
  PROMPT_COMMAND="__devc_history_seed${PROMPT_COMMAND:+$'\n'${PROMPT_COMMAND}}"
fi

#######################################
# Run Claude Code with devc's settings and system prompt, except in Remote
# Control server mode, which refuses --settings.
# Arguments:
#   Arguments for claude.
#######################################
function claude() {
  if [[ "${1:-}" == "remote-control" ]]; then
    command claude "$@"
    return
  fi
  command claude --settings /opt/devc/claude-settings.json \
    --append-system-prompt-file /opt/devc/claude-prompt.md "$@"
}
