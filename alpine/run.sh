#!/bin/sh
cd /opt/irohaiku-tg || exit 1
export GOMEMLIMIT=128MiB
exec /opt/irohaiku-tg/irohaiku-bot >>/var/log/irohaiku-tg.log 2>&1
