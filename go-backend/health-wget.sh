#!/bin/sh
# Older Compose files use two GNU-only flags. Always run the real HTTP
# probe and propagate its exit status, including for an unreachable panel.
if [ "$#" -eq 4 ] && [ "$1" = --no-verbose ] && [ "$2" = --tries=1 ] && [ "$3" = --spider ]; then
    exec /bin/busybox wget -q --spider "$4"
fi
exec /bin/busybox wget "$@"
