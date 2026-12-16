#!/bin/sh
# Runs gitj on a repository under a virtual display, sends it input with
# xdotool, and saves a screenshot.
# Usage: shot.sh <repository> <out.png> [xdotool arguments...]
bin="$(cd "$(dirname "$0")/.." && pwd)/gitj"
repo="$1"; out="$2"; shift 2
[ -n "$INSIDE_XVFB" ] || INSIDE_XVFB=1 exec xvfb-run -a -s "-screen 0 1600x1000x24" "$0" "$repo" "$out" "$@"
"$bin" $GITJ_FLAGS "$repo" 2>"$out.log" &
pid=$!
sleep "${STARTUP:-3}"
[ $# -gt 0 ] && xdotool "$@"
sleep 1
import -window root "$out"
kill $pid
wait $pid 2>/dev/null
cat "$out.log"; rm -f "$out.log"
