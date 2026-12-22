#!/usr/bin/env bash
# demo/review.sh — an interactive review session, offline.
#
# Opens a short data-handling policy in `nomos review`. The policy has one
# contradiction between two sections and two places where the wording leaves a
# question open. You answer; nomos re-checks after every answer and, at the end,
# offers to write the revised policy and your decisions.
#
# Hermetic: no model, no API key, no network. The reading of each sentence comes
# from committed fixtures in demo/review/lifts/, which cover the policy as
# written and every fix on the menus. Wording you type yourself needs a model to
# read it, so offline it is reported as "could not be read"; run the same command
# with --llm-backend anthropic (or fireworks) to have it read for real.
#
# The policy is copied to a temporary directory first, so nothing in the
# repository changes.
#
#   bash demo/review.sh
set -eu
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
if [ ! -x "$ROOT/nomos" ]; then (cd "$ROOT" && go build -o nomos ./cmd/nomos); fi
command -v z3 >/dev/null || { echo "demo: z3 not found on PATH" >&2; exit 1; }
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
cp "$ROOT/demo/review/policy.md" "$WORK/policy.md"
# The stub backend reads fixtures from .nomos/stub-lifts by default, so with the
# fixtures placed there the commands below are exactly the commands shown.
mkdir -p "$WORK/.nomos"
cp -r "$ROOT/demo/review/lifts" "$WORK/.nomos/stub-lifts"
cd "$WORK"
PATH="$ROOT:$PATH"
show(){ printf '\n\033[1m$\033[0m %s\n' "$1"; }

show 'cat policy.md'
cat policy.md
show 'nomos review policy.md'
nomos review policy.md || true

if [ -f policy.answers.json ]; then
  show 'nomos check --interpret=on --answers policy.answers.json policy.md'
  nomos check --interpret=on --answers policy.answers.json policy.md 2>/dev/null && rc=0 || rc=$?
  if [ "$rc" -eq 0 ]; then printf '\033[1;32m  exit 0\033[0m\n\n'; else printf '\033[1;31m  exit %s\033[0m\n\n' "$rc"; fi
fi
