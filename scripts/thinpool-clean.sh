#!/usr/bin/env bash
set -euo pipefail

if dmsetup info pool >/dev/null 2>&1; then
  for m in $(dmsetup ls --target thin | awk '{print $1}'); do
    dmsetup remove -f "$m" || true
  done
  dmsetup remove -f pool || true
fi

for lf in pool_meta pool_data; do
  if losetup -a | grep -q "$lf"; then
    dev=$(losetup -a | grep "$lf" | awk -F: '{print $1}')
    losetup -d "$dev" || true
  fi
done

rm -f pool_meta pool_data || true
echo "Cleaned thin-pool and loop devices."
