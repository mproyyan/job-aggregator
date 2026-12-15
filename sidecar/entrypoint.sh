#!/bin/sh
set -eu

mkdir -p /data/aa-home/sites

if [ -d /data/specs ]; then
  for f in /data/specs/*.json; do
    if [ -f "$f" ]; then
      cp -f "$f" /data/aa-home/sites/
    fi
  done
fi

exec api-anything "$@"
