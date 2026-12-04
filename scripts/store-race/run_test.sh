#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/store-race-test.XXXXXX")
trap 'rm -rf "$work"' EXIT
fakebin="$work/bin"
mkdir -p "$fakebin"

cat >"$fakebin/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "$*" == *'test -race -c '* ]]; then
  out=
  while (($#)); do [[ $1 == -o ]] && { out=$2; shift; }; shift; done
  cp "$FAKE_RUNNER" "$out"
  chmod +x "$out"
  exit 0
fi
exit 99
EOF
cat >"$work/runner" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ $1 == -test.list ]]; then printf '%s\n' TestPass TestRace TestFail; exit 0; fi
case "$*" in *TestPass*) echo '--- PASS: TestPass (0.01s)' ;; esac
case "$*" in *TestRace*) echo 'WARNING: DATA RACE'; echo '--- PASS: TestRace (0.01s)' ;; esac
case "$*" in
  *TestFail*)
    if [[ ${FAKE_FAIL:-0} == 1 ]]; then echo '--- FAIL: TestFail (0.01s)'; exit 1; fi
    echo '--- PASS: TestFail (0.01s)'
    ;;
esac
EOF
chmod +x "$fakebin/go" "$work/runner"

out="$work/evidence"
FAKE_RUNNER="$work/runner" PATH="$fakebin:$PATH" OUT="$out" CHUNK=2 TIMEOUT=1m \
  bash "$root/scripts/store-race/run.sh"
grep -q $'races=1' "$out/summary.tsv"
grep -q $'rc=0' "$out/summary.tsv"
test "$(grep -c 'complete=yes' "$out/summary.tsv")" -eq 2
grep -q $'chunk.001\ttests=1\tpass=1\tfail=0\tskip=0' "$out/summary.tsv"
! PATH="$fakebin:$PATH" OUT="$out" bash "$root/scripts/store-race/run.sh" >/dev/null 2>&1
grep -q $'tests=3' "$out/plan.txt"
test "$(wc -l < "$out/tests.txt")" -eq 3

out_fail="$work/evidence-fail"
if FAKE_FAIL=1 FAKE_RUNNER="$work/runner" PATH="$fakebin:$PATH" OUT="$out_fail" CHUNK=2 TIMEOUT=1m \
  bash "$root/scripts/store-race/run.sh" >/dev/null 2>&1; then
  echo 'expected failing chunk to preserve nonzero status' >&2
  exit 1
fi
grep -q $'chunk.001\ttests=1\tpass=0\tfail=1\tskip=0' "$out_fail/summary.tsv"
grep -q $'rc=1' "$out_fail/summary.tsv"

echo 'store-race: regression passed'
