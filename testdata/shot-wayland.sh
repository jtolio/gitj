#!/bin/sh
# Runs gitj under a headless Wayland compositor (sway) and saves a
# screenshot with grim. This exercises the Wayland backend without a
# display. Usage: shot-wayland.sh <repository> <out.png>
bin="$(cd "$(dirname "$0")/.." && pwd)/gitj"
export XDG_RUNTIME_DIR="$(mktemp -d)"
chmod 700 "$XDG_RUNTIME_DIR"
printf 'output HEADLESS-1 resolution 1600x1000\ndefault_border none\n' > "$XDG_RUNTIME_DIR/config"
WLR_BACKENDS=headless WLR_RENDERER=pixman WLR_LIBINPUT_NO_DEVICES=1 \
	sway -c "$XDG_RUNTIME_DIR/config" >"$XDG_RUNTIME_DIR/sway.log" 2>&1 &
sway=$!
sleep 2
export WAYLAND_DISPLAY="$(basename "$(ls "$XDG_RUNTIME_DIR"/wayland-* | grep -v lock | head -1)")"
env -u DISPLAY "$bin" "$1" 2>"$XDG_RUNTIME_DIR/gitj.log" &
pid=$!
sleep 4
grim "$2"
kill $pid; wait $pid 2>/dev/null
kill $sway; wait $sway 2>/dev/null
echo "--- gitj stderr:"; cat "$XDG_RUNTIME_DIR/gitj.log"
echo "--- sway log tail:"; tail -5 "$XDG_RUNTIME_DIR/sway.log"
rm -rf "$XDG_RUNTIME_DIR"
