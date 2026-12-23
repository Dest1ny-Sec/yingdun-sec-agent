#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
image="${AGENT_IMAGE:-destiny-agent:hosted}"
output="${AGENT_ARCHIVE:-agent.tar.gz}"
# Build all dependencies and tools before entering the offline sandbox.
docker build --platform linux/amd64 -t "$image" .
docker image inspect "$image" --format '{{.Os}}/{{.Architecture}}' | grep -qx linux/amd64
docker run --rm --entrypoint bash "$image" -euc 'command -v destiny-agent; command -v python3; command -v nmap; command -v ffuf; destiny-agent -h'
tmp="${output}.partial"
trap 'rm -f "$tmp"' EXIT
docker save "$image" | gzip > "$tmp"
bytes=$(wc -c < "$tmp")
if (( bytes > 3000000000 )); then echo 'Image archive exceeds 3 GB' >&2; exit 1; fi
mv "$tmp" "$output"
gzip -t "$output"
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$output" > "$output.sha256"
else
  shasum -a 256 "$output" > "$output.sha256"
fi
echo "Created $output ($bytes bytes)"
