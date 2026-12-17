#!/usr/bin/env bash
# Generic prune wrapper for any Cosmos SDK / CometBFT node.
# Stops the node, runs cosmotrim, and ALWAYS starts the node again.
#
# Usage:
#   prune.sh -s <systemd-service> -d <node-home-or-data-dir> [options]
#
# Example (cron, every Saturday):
#   0 0 * * 6 /home/user/prune.sh -s atomoned -d /home/user/.atomone
#
# Options:
#   -s  systemd service name of the node            (required)
#   -d  node home (~/.simapp) or its data/ dir     (required)
#   -b  newest blocks to keep            (default 1000)
#   -v  newest app versions to keep      (default 10)
#   -g  minimum free GB required         (default 3)
#   -l  log file                         (default ~/cosmotrim-<service>.log)
#   -p  path to cosmotrim                (default: from PATH)
#   -x  delete tx_index.db instead of pruning it (fast, but ALL indexed txs,
#       recent ones too, become unsearchable until the node indexes new blocks)
#   -n  dry run: node is NOT stopped, nothing is changed
#   -S  install a sudoers rule so this user may run "systemctl stop/start
#       <service>" without a password (needed for cron), then exit.
#       Only -s is required. Asks for your sudo password once.
set -uo pipefail

SERVICE="" DATA="" BLOCKS=1000 VERSIONS=10 MIN_FREE_GB=3 LOG="" PRUNER="" DRY=0 DROP_TX=0 SUDOERS=0

usage() { sed -n '2,24p' "$0" | sed 's/^# \{0,1\}//'; exit "${1:-1}"; }

while getopts "s:d:b:v:g:l:p:nxSh" opt; do
  case $opt in
    s) SERVICE=$OPTARG ;;
    d) DATA=$OPTARG ;;
    b) BLOCKS=$OPTARG ;;
    v) VERSIONS=$OPTARG ;;
    g) MIN_FREE_GB=$OPTARG ;;
    l) LOG=$OPTARG ;;
    p) PRUNER=$OPTARG ;;
    n) DRY=1 ;;
    x) DROP_TX=1 ;;
    S) SUDOERS=1 ;;
    h) usage 0 ;;
    *) usage 1 ;;
  esac
done

# Install a sudoers rule limited to stop/start of this one service.
install_sudoers() {
  [ -n "$SERVICE" ] || { echo "-S needs -s <service>" >&2; exit 1; }
  local user sysctl file tmp dir=${SUDOERS_DIR:-/etc/sudoers.d}
  user=$(id -un)
  [ "$user" != root ] || { echo "run -S as the normal user that runs cron, not root" >&2; exit 1; }
  # Names go into a sudoers file: allow only plain characters.
  [[ $user =~ ^[A-Za-z0-9_][A-Za-z0-9_-]*$ ]] || { echo "unsafe user name: $user" >&2; exit 1; }
  [[ $SERVICE =~ ^[A-Za-z0-9_.@-]+$ ]] || { echo "unsafe service name: $SERVICE" >&2; exit 1; }
  sysctl=$(command -v systemctl) || { echo "systemctl not found" >&2; exit 1; }
  [[ $sysctl == /* ]] || { echo "systemctl path is not absolute: $sysctl" >&2; exit 1; }
  # sudoers.d ignores names containing '.', so keep the file name plain.
  file="$dir/cosmotrim-prune-${SERVICE//[^A-Za-z0-9_-]/_}"
  tmp=$(mktemp) || exit 1
  trap 'rm -f "$tmp"' EXIT
  echo "$user ALL=(root) NOPASSWD: $sysctl stop $SERVICE, $sysctl start $SERVICE" > "$tmp"
  echo "Rule to install in $file:"; sed 's/^/  /' "$tmp"
  sudo visudo -cf "$tmp" >/dev/null || { echo "sudoers syntax check failed, nothing installed" >&2; exit 1; }
  sudo install -m 0440 -o root -g root "$tmp" "$file" || { echo "install failed" >&2; exit 1; }
  echo "Installed. $user can now stop/start $SERVICE without a password."
  echo "Test: sudo -n $sysctl start $SERVICE"
  exit 0
}
[ "$SUDOERS" -eq 1 ] && install_sudoers

[ -n "$SERVICE" ] && [ -n "$DATA" ] || usage 1

LOG=${LOG:-$HOME/cosmotrim-$SERVICE.log}
# Show progress on the terminal when run by hand; under cron (no tty) write only
# to the log file so cron does not mail the output.
if [ -t 1 ]; then TTY=1; else TTY=0; fi
log() {
  local line; line="$(date '+%F %T') [prune.sh] $*"
  echo "$line" >> "$LOG"
  [ "$TTY" -eq 1 ] && echo "$line"
  return 0
}

# Fatal error: written to the log as well as stderr, so a cron run that stops
# early still leaves a trace.
die() {
  echo "$(date '+%F %T') [prune.sh] ERROR: $*" >> "$LOG"
  echo "$*" >&2
  exit 1
}

EXTRA=()
[ "$DROP_TX" -eq 1 ] && EXTRA+=(--drop-tx-index)

# Accept either the node home or its data dir.
[ -d "$DATA/data" ] && DATA="$DATA/data"
[ -d "$DATA" ] || die "data dir not found: $DATA"

[ -n "$PRUNER" ] || PRUNER=$(command -v cosmotrim || echo "$HOME/go/bin/cosmotrim")
[ -x "$PRUNER" ] || die "cosmotrim not found: $PRUNER (use -p)"

if [ "$DRY" -eq 1 ]; then
  "$PRUNER" prune "$DATA" --blocks "$BLOCKS" --versions "$VERSIONS" ${EXTRA[@]+"${EXTRA[@]}"} --dry-run 2>&1 | tee -a "$LOG"
  exit "${PIPESTATUS[0]}"
fi

start_node() {
  if sudo systemctl start "$SERVICE"; then
    log "$SERVICE started"
  else
    log "ERROR: failed to start $SERVICE"
  fi
}

log "=== start ($SERVICE, $DATA) ==="

# Check space before stopping the node. Compaction needs temporary room.
free_gb=$(df -BG --output=avail "$DATA" | tail -1 | tr -dc '0-9')
if [ "${free_gb:-0}" -lt "$MIN_FREE_GB" ]; then
  log "ERROR: only ${free_gb}G free (< ${MIN_FREE_GB}G), prune skipped"
  exit 1
fi

if ! sudo systemctl stop "$SERVICE"; then
  log "ERROR: could not stop $SERVICE, nothing was pruned"
  exit 1
fi
trap start_node EXIT

if [ "$TTY" -eq 1 ]; then
  "$PRUNER" prune "$DATA" --blocks "$BLOCKS" --versions "$VERSIONS" ${EXTRA[@]+"${EXTRA[@]}"} 2>&1 | tee -a "$LOG"
  rc=${PIPESTATUS[0]}
else
  "$PRUNER" prune "$DATA" --blocks "$BLOCKS" --versions "$VERSIONS" ${EXTRA[@]+"${EXTRA[@]}"} >> "$LOG" 2>&1
  rc=$?
fi
if [ "$rc" -ne 0 ]; then
  log "ERROR: pruner exited with code $rc (see lines above)"
else
  log "prune OK; $(du -sh "$DATA" | cut -f1) in $DATA"
fi

# Keep the log from growing forever.
tail -n 3000 "$LOG" > "$LOG.tmp" && mv "$LOG.tmp" "$LOG"
exit "$rc"
