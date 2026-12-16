#!/bin/sh
# Builds gitj and installs it for the current user: the binary, the
# desktop entry and the icon.
#
# usage: install.sh [--uninstall] [prefix]
#
# The prefix is $HOME/.local unless given. The binary goes to
# <prefix>/bin, and the desktop entry and the icon below <prefix>/share.
set -e

uninstall=
if [ "$1" = "--uninstall" ]; then
	uninstall=1
	shift
fi
case "$1" in
-*)
	echo "usage: install.sh [--uninstall] [prefix]" >&2
	exit 2
	;;
esac
prefix="${1:-$HOME/.local}"
bin="$prefix/bin"
applications="$prefix/share/applications"
icons="$prefix/share/icons/hicolor/scalable/apps"

# refresh tells the desktop about changed entries and icons. The tools
# are optional, and a desktop without them reads the directories itself.
refresh() {
	if command -v update-desktop-database >/dev/null 2>&1; then
		update-desktop-database "$applications" 2>/dev/null || true
	fi
	if command -v gtk-update-icon-cache >/dev/null 2>&1; then
		gtk-update-icon-cache -q -t "$prefix/share/icons/hicolor" 2>/dev/null || true
	fi
}

if [ -n "$uninstall" ]; then
	rm -f "$bin/gitj" "$applications/gitj.desktop" "$icons/gitj.svg"
	refresh
	echo "removed gitj from $prefix"
	exit 0
fi

cd "$(dirname "$0")"
go build -o gitj .

mkdir -p "$bin" "$applications" "$icons"
install -m 755 gitj "$bin/gitj"
install -m 644 desktop/gitj.svg "$icons/gitj.svg"
# The entry names the installed binary, so that it starts from a menu
# even when the binary's directory is not on the PATH of the desktop.
sed "s|^Exec=gitj|Exec=$bin/gitj|" desktop/gitj.desktop >"$applications/gitj.desktop"
chmod 644 "$applications/gitj.desktop"
refresh

echo "installed gitj to $bin/gitj"
case ":$PATH:" in
*":$bin:"*) ;;
*) echo "note: $bin is not on your PATH, so add it to run gitj by name" ;;
esac
