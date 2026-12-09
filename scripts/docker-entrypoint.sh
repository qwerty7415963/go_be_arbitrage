#!/bin/sh
set -e

attempt=1
until /app/arbitrage-be migrate up; do
    if [ "$attempt" -ge 5 ]; then
        echo "migrate up failed after 5 attempts" >&2
        exit 1
    fi
    attempt=$((attempt + 1))
    sleep 2
done

exec /app/arbitrage-be
