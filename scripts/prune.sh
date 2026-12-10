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
#   -n  dry run: node is NOT stopped, nothing is changed
set -uo pipefail

SERVICE="" DATA="" BLOCKS=1000 VERSIONS=10 MIN_FREE_GB=3 LOG="" PRUNER="" DRY=0

usage() { sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'; exit "${1:-1}"; }

while getopts "s:d:b:v:g:l:p:nh" opt; do
  case $opt in
    s) SERVICE=$OPTARG ;;
    d) DATA=$OPTARG ;;
    b) BLOCKS=$OPTARG ;;
    v) VERSIONS=$OPTARG ;;
    g) MIN_FREE_GB=$OPTARG ;;
    l) LOG=$OPTARG ;;
    p) PRUNER=$OPTARG ;;
    n) DRY=1 ;;
    h) usage 0 ;;
    *) usage 1 ;;
  esac
done

[ -n "$SERVICE" ] && [ -n "$DATA" ] || usage 1

# Accept either the node home or its data dir.
[ -d "$DATA/data" ] && DATA="$DATA/data"
[ -d "$DATA" ] || { echo "data dir not found: $DATA" >&2; exit 1; }

[ -n "$PRUNER" ] || PRUNER=$(command -v cosmotrim || echo "$HOME/go/bin/cosmotrim")
[ -x "$PRUNER" ] || { echo "cosmotrim not found: $PRUNER (use -p)" >&2; exit 1; }

LOG=${LOG:-$HOME/cosmotrim-$SERVICE.log}
log() { echo "$(date '+%F %T') [prune.sh] $*" >> "$LOG"; }

if [ "$DRY" -eq 1 ]; then
  "$PRUNER" prune "$DATA" --blocks "$BLOCKS" --versions "$VERSIONS" --dry-run 2>&1 | tee -a "$LOG"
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

"$PRUNER" prune "$DATA" --blocks "$BLOCKS" --versions "$VERSIONS" >> "$LOG" 2>&1
rc=$?
if [ "$rc" -ne 0 ]; then
  log "ERROR: pruner exited with code $rc (see lines above)"
else
  log "prune OK; $(du -sh "$DATA" | cut -f1) in $DATA"
fi

# Keep the log from growing forever.
tail -n 3000 "$LOG" > "$LOG.tmp" && mv "$LOG.tmp" "$LOG"
exit "$rc"
