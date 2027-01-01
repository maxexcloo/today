#!/usr/bin/env bash
# Runs the plugin's tests inside KOReader itself, without a screen. KOREADER is the folder its reader.lua is in.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
koreader=${KOREADER:-$(mise where github:koreader/koreader)/lib/koreader}
scratch=$(mktemp -d)
trap 'kill "${server:-}" 2>/dev/null || true; rm -rf -- "$scratch"' EXIT

mkdir "$scratch/certificates" "$scratch/home"
python3 "$here/server.py" "$scratch/certificates" >"$scratch/port" &
server=$!
for _ in {1..100}; do
  if [ -s "$scratch/port" ]; then break; fi
  sleep 0.1
done

cd "$koreader"
KO_HOME="$scratch/home" TODAY_CA="$scratch/certificates/ca.crt" TODAY_PLUGIN="$here/../today.koplugin" TODAY_PORT=$(cat "$scratch/port") ./luajit "$here/run.lua" "$here"
