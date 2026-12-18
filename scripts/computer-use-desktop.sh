#!/bin/sh
set -eu
umask 077

scratch=$1
export HOME="$scratch/home"
mkdir -p "$HOME"
cookie=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
printf '%s\n' "$cookie" > "$scratch/cookie"
touch "$XAUTHORITY"
xauth add "$DISPLAY" MIT-MAGIC-COOKIE-1 "$cookie"

Xvfb "$DISPLAY" -screen 0 1280x800x24 -auth "$XAUTHORITY" -nolisten tcp -noreset &
display_pid=$!
wm_pid=
bus_pid=
terminal_pid=
cleanup() {
    for pid in "$terminal_pid" "$wm_pid" "$bus_pid" "$display_pid"; do
        if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; fi
    done
    wait
}
trap 'exit 0' TERM INT
trap cleanup EXIT

for attempt in 1 2 3 4 5 6 7 8 9 10; do
    if xprop -root 2>/dev/null; then
        dbus-daemon --session --address="$DBUS_SESSION_BUS_ADDRESS" --nofork &
        bus_pid=$!
        xfwm4 --compositor=off &
        wm_pid=$!
        xterm -xrm 'XTerm*VT100.translations: #override Ctrl <Key>V: insert-selection(CLIPBOARD)' &
        terminal_pid=$!
        for check in 1 2 3 4 5 6 7 8 9 10; do
            if xprop -root _NET_SUPPORTING_WM_CHECK | grep -q 'window id'; then
                touch "$scratch/ready"
                wait "$display_pid"
                exit
            fi
            kill -0 "$display_pid" "$wm_pid"
            sleep .2
        done
        exit 1
    fi
    kill -0 "$display_pid"
    sleep .3
done
exit 1
