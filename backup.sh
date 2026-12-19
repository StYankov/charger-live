#!/bin/sh
set -eu
set -o pipefail
umask 077
: "${AGE_RECIPIENT:?Set the offline age public recipient}"
dir=${BACKUP_DIR:-/backups}
mkdir -p "$dir"
trap 'rm -f "$dir/.partial"' EXIT
while true; do
    file="$dir/charger-$(date -u +%Y%m%dT%H%M%SZ).dump.age"
    pg_dump --no-owner --no-acl --format=custom | age -r "$AGE_RECIPIENT" > "$dir/.partial"
    mv "$dir/.partial" "$file"
    echo "Encrypted $file"
    if [ "${1:-}" = once ]; then exit 0; fi
    sleep 86400
done
