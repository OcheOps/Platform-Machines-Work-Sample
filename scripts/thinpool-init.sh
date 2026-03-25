#!/usr/bin/env bash
set -euo pipefail

: "${POOL_META:=pool_meta}"
: "${POOL_DATA:=pool_data}"

fallocate -l 1M  "$POOL_META"
fallocate -l 2G  "$POOL_DATA"

METADATA_DEV="$(losetup -f --show "$POOL_META")"
DATA_DEV="$(losetup -f --show "$POOL_DATA")"

dmsetup create --verifyudev pool --table "0 4194304 thin-pool ${METADATA_DEV} ${DATA_DEV} 2048 32768"

echo "pool created at /dev/mapper/pool"
