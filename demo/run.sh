#!/usr/bin/env bash
# demo/run.sh — nomos in about ninety seconds, on real published standards.
#
#   1. Three contradictions in published IETF RFCs, each later confirmed by an
#      official erratum, each proven here by z3.
#   2. One of them reconciled in prose and re-checked: the proof goes away.
#   3. A whole RFC (6750, 133 paragraphs) checked end to end: no false alarms.
#   4. The detection-soundness gate on synthesized planted-defect specs.
#
# Hermetic: no model, no API key, no network. The prose-to-constraint lifts are
# committed fixtures in demo/lifts/ (that half is the model's job; bring your
# own). Everything after the lift is live: every command shown is the command
# run, and the only external dependency is z3 on PATH.
#
#   bash demo/run.sh              # instant
#   PACE=1 bash demo/run.sh       # paced, as recorded
#
# To record it: vhs demo/demo.tape
set -u
C=$'\033[1;36m'; G=$'\033[1;32m'; Y=$'\033[1;33m'; R=$'\033[1;31m'
D=$'\033[2m'; B=$'\033[1m'; Z=$'\033[0m'
pace(){ [ -n "${PACE:-}" ] && sleep "$(awk "BEGIN{print ${1:-1}*${PACE}}")"; return 0; }
act(){ printf '\n%s── %s ──%s\n\n' "$C" "$1" "$Z"; pace 1.2; }
say(){ printf '%s%s%s\n' "$D" "$1" "$Z"; }
run(){ # type the command, then actually run it and show its exit code
  printf '%s$%s ' "$B" "$Z"
  local s="$1" i
  for ((i=0; i<${#s}; i++)); do printf '%s' "${s:$i:1}"; [ -n "${PACE:-}" ] && sleep 0.02; done
  printf '\n'; pace 0.4
  eval "$1"; local rc=$?
  case "$1" in nomos*) ;; *) return 0;; esac   # exit codes matter for nomos only
  if [ "$rc" -eq 0 ]; then printf '%s  exit 0%s\n' "$G" "$Z"; else printf '%s  exit %s%s\n' "$R" "$rc" "$Z"; fi
  return 0
}
erratum(){ printf '%s  ▸ confirmed by the IETF: %s%s%s\n' "$B" "$Y" "$1" "$Z"; pace 3; }

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
if [ ! -x "$ROOT/nomos" ]; then (cd "$ROOT" && go build -o nomos ./cmd/nomos) || exit 1; fi
command -v z3 >/dev/null || { echo "demo: z3 not found on PATH" >&2; exit 1; }
PATH="$ROOT:$PATH"   # so the displayed command is the executed command
cd "$ROOT/demo" || exit 1
CHECK="nomos check --no-cache --stub-dir lifts"

printf '\n%s═══ nomos: a prover for contradictions in specifications ═══%s\n\n' "$C" "$Z"
printf '%sPublished Internet standards contradict themselves. nomos proves where.%s\n' "$B" "$Z"
say 'No model, no API key, no network in this run: just z3.'
pace 3

act '1. Two sentences from RFC 6265 (HTTP cookies)'
run "sed -n '3p;5p' rfc6265-setcookie.md | fold -sw 96"
pace 4
run "$CHECK rfc6265-setcookie.md"
erratum 'Erratum 7604, Verified 2025-02-12'

act '2. The same proof, two more standards'
run "$CHECK rfc7519-jose-header.md"
erratum 'Erratum 8060 (RFC 7519, JWT), Verified 2025-04-03'
run "$CHECK rfc7231-content-length.md"
erratum 'Erratum 5806 (RFC 7231, HTTP), Held for Document Update'

act '3. Reconcile the prose, and the proof goes away'
run "diff rfc6265-setcookie.md rfc6265-setcookie-fixed.md | grep '^> U' | cut -c1-60"
pace 1.5
run "$CHECK rfc6265-setcookie-fixed.md"
pace 3

act '4. It does not cry wolf: all of RFC 6750 (OAuth bearer tokens)'
run "$CHECK rfc6750-oauth-bearer.md"
say '133 paragraphs, 62 lifted requirements, zero false alarms. And where the lift may'
say 'have missed something, nomos says so instead of staying quiet.'
pace 3

act '5. Detection is measured, not asserted'
say 'Synthesized specs with planted contradictions and clean controls, 15 defect flavors:'
run "nomos corpus matrix --gate --count=20 --seed=1 2>&1 | tail -2"
say 'CI runs the same gate at 6000 specs on every release.'
pace 3

printf '\n%sA reported contradiction is always a solver proof naming your exact sentences.%s\n' "$B" "$Z"
say 'The lifts above are committed fixtures. nomos proves; your model reads. Bring your own.'
printf '\n%s▸ Every claim, as a command you run yourself:  %sdocs/verify.md%s\n\n' "$B" "$G" "$Z"
pace 4
