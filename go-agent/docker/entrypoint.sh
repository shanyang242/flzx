#!/bin/sh
# The data volume contains configuration and state only. Never execute
# a writable volume's copy with bootstrap privileges.
set -eu
cd /etc/flzx-agent
ulimit -c 0
exec /usr/local/bin/flzx-agent "$@"
