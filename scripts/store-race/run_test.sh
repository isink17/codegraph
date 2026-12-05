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
case "$*" in *TestRace*)
  if [[ ${FAKE_RACE:-0} == 1 ]]; then echo 'WARNING: DATA RACE'; fi
  echo '--- PASS: TestRace (0.01s)' ;;
esac
case "$*" in
  *TestFail*)
    if [[ ${FAKE_FAIL:-0} == 1 ]]; then echo '--- FAIL: TestFail (0.01s)'; exit 1; fi
    echo '--- PASS: TestFail (0.01s)'
    ;;
esac
exit 0
EOF
chmod +x "$fakebin/go" "$work/runner"

out="$work/evidence"
FAKE_RUNNER="$work/runner" PATH="$fakebin:$PATH" OUT="$out" CHUNK=2 TIMEOUT=1m \
  bash "$root/scripts/store-race/run.sh"
grep -q $'races=0' "$out/summary.tsv"
grep -q $'rc=0' "$out/summary.tsv"
test "$(grep -c 'complete=yes' "$out/summary.tsv")" -eq 2
grep -q $'chunk.001\ttests=1\tpass=1\tfail=0\tskip=0' "$out/summary.tsv"
RESUME=1 OUT="$out" CHUNK=2 PATH="$fakebin:$PATH" bash "$root/scripts/store-race/run.sh"
! PATH="$fakebin:$PATH" OUT="$out" bash "$root/scripts/store-race/run.sh" >/dev/null 2>&1
grep -q $'tests=3' "$out/plan.txt"
test "$(wc -l < "$out/tests.txt")" -eq 3

out_race="$work/evidence-race"
if FAKE_RACE=1 FAKE_RUNNER="$work/runner" PATH="$fakebin:$PATH" OUT="$out_race" CHUNK=2 TIMEOUT=1m \
  bash "$root/scripts/store-race/run.sh" >/dev/null 2>&1; then
  echo 'expected race report to fail qualification' >&2
  exit 1
fi
grep -q $'races=1' "$out_race/summary.tsv"

out_fail="$work/evidence-fail"
if FAKE_FAIL=1 FAKE_RUNNER="$work/runner" PATH="$fakebin:$PATH" OUT="$out_fail" CHUNK=2 TIMEOUT=1m \
  bash "$root/scripts/store-race/run.sh" >/dev/null 2>&1; then
  echo 'expected failing chunk to preserve nonzero status' >&2
  exit 1
fi
grep -q $'chunk.001\ttests=1\tpass=0\tfail=1\tskip=0' "$out_fail/summary.tsv"
grep -q $'rc=1' "$out_fail/summary.tsv"

for kind in altered missing empty truncated wrong-identity duplicate-summary bad-count; do
  copy="$work/evidence-$kind"
  cp -R "$out" "$copy"
  case "$kind" in
    altered) printf 'TestOther\nTestRace\n' >"$copy/chunk.000" ;;
    missing) rm "$copy/chunk.001" ;;
    empty) : >"$copy/chunk.000.log" ;;
    truncated) printf '%s\n' '--- PASS: TestPass (0.01s)' >"$copy/chunk.000.log" ;;
    wrong-identity) printf '%s\n%s\n' '--- PASS: TestOther (0.01s)' '--- PASS: TestRace (0.01s)' >"$copy/chunk.000.log" ;;
    duplicate-summary) cp "$copy/summary.tsv" "$copy/summary.tmp"; cat "$copy/summary.tmp" >>"$copy/summary.tsv"; rm "$copy/summary.tmp" ;;
    bad-count) sed 's/races=0/races=1/' "$copy/summary.tsv" >"$copy/summary.tmp" && mv "$copy/summary.tmp" "$copy/summary.tsv" ;;
  esac
  if RESUME=1 OUT="$copy" CHUNK=2 PATH="$fakebin:$PATH" bash "$root/scripts/store-race/run.sh" >/dev/null 2>&1; then
    echo "expected $kind evidence refusal" >&2
    exit 1
  fi
done

gitwork="$work/git-provenance"
mkdir -p "$gitwork"
git -C "$gitwork" init -q
git -C "$gitwork" config user.email test@example.invalid
git -C "$gitwork" config user.name test
printf 'base\n' >"$gitwork/internal.go"
git -C "$gitwork" add internal.go && git -C "$gitwork" commit -qm base
base=$(git -C "$gitwork" rev-parse HEAD)
printf 'staged\n' >"$gitwork/internal.go"
printf 'untracked\n' >"$gitwork/dependency.go"
test -n "$(git -C "$gitwork" status --porcelain --untracked-files=all)"
git -C "$gitwork" add internal.go
test -n "$(git -C "$gitwork" diff --name-only "$base")"
printf 'scripts/store-race/run.sh\n' | while IFS= read -r p; do case "$p" in scripts/store-race/run.sh|scripts/store-race/run_test.sh) ;; *) exit 1 ;; esac; done

echo 'store-race: regression passed'
