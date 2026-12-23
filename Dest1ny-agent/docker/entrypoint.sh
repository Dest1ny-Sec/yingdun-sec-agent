#!/usr/bin/env bash
# Container entrypoint for the TSecBench hosted sandbox.
#
# The platform starts this image with BENCHMARK_TOKEN / BENCHMARK_BASE_URL
# injected and expects the agent to begin solving immediately, so the default
# action is a benchmark run. No arguments are required.
#
# Environment (all optional except those the platform injects):
#   BENCHMARK_TOKEN        injected by the platform
#   BENCHMARK_BASE_URL     injected by the platform
#   TS_LLM_KEY             model gateway key        (required)
#   TS_LLM_BASE_URL        model gateway base URL   (required)
#   TS_LLM_MODEL           model id                 (required)
#   BENCH_CONCURRENCY      challenges in flight, 1..3   (default 3)
#   BENCH_ONLY             comma separated unique_codes (default: all)
#   BENCH_HINT             "1" to request hints before solving
#   TS_TOOLS               default|files            (default default)
#   TS_WORK_DIR            base directory           (default /work)
set -euo pipefail

log() { echo "[entrypoint] $*" >&2; }

require() {
  local name=$1
  if [[ -z "${!name:-}" ]]; then
    log "ERROR: $name is required but not set"
    exit 64
  fi
}

if [[ "${1:-}" == "shell" ]]; then
  exec bash
fi
if [[ "${1:-}" == "version" ]]; then
  exec destiny-agent -h
fi

require BENCHMARK_TOKEN
require BENCHMARK_BASE_URL
require TS_LLM_KEY
require TS_LLM_BASE_URL
require TS_LLM_MODEL

export TS_HOSTED=1
export GOMAXPROCS="${GOMAXPROCS:-8}"
export GOMEMLIMIT="${GOMEMLIMIT:-8GiB}"
work_dir="${TS_WORK_DIR:-/work}"
mkdir -p "$work_dir"
cd "$work_dir"

# The managed sandbox has no public internet: only the benchmark API and the
# model gateway are reachable. Warn once so a silent tool failure is
# explainable from the log rather than looking like a mystery bug.
log "sandbox egress note: only the benchmark API and the model gateway are reachable"

args=(
  -bench
  -bench-concurrency "${BENCH_CONCURRENCY:-3}"
  -bench-revisits "${BENCH_REVISITS:-1}"
  -bench-startup-timeout "${BENCH_STARTUP_TIMEOUT:-10m}"
  -bench-slice-turns "${BENCH_SLICE_TURNS:-24}"
  -bench-root "$work_dir/bench"
  -tools "${TS_TOOLS:-default}"
  -workers "${TS_WORKERS:-1}"
  -context-window "${TS_CONTEXT_WINDOW:-128000}"
  -idle-timeout "${TS_IDLE_TIMEOUT:-5m}"
  -retries "${TS_RETRIES:-3}"
  -control-interval "${TS_CONTROL_INTERVAL:-60s}"
  -max-rounds "${TS_MAX_ROUNDS:-0}"
)
if [[ "${TS_NO_CONTROL:-}" == "1" ]]; then args+=(-no-control); fi
if [[ -n "${BENCH_ONLY:-}" ]]; then
  args+=(-bench-only "$BENCH_ONLY")
fi
if [[ "${BENCH_HINT:-}" == "1" ]]; then
  args+=(-bench-hint)
fi

log "starting benchmark run: ${args[*]}"
exec destiny-agent "${args[@]}"
