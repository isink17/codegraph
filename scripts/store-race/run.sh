#!/usr/bin/env bash
# Runs every internal/store test under -race in independently completing
# chunks. Under -race the pure-Go SQLite driver is itself instrumented, so one
# whole-package run takes longer than a practical go test timeout.
#
# Usage: scripts/store-race/run.sh [chunk...]   (no args: every chunk)
# Env: OUT (log dir, default a new temp dir), RESUME=1 (reuse verified OUT),
#      CHUNK (tests per chunk, 40), TIMEOUT (per chunk, 30m).
set -uo pipefail

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
OUT=${OUT:-$(mktemp -d "${TMPDIR:-/tmp}/store-race.XXXXXX")} || exit 1
CHUNK=${CHUNK:-40}
TIMEOUT=${TIMEOUT:-30m}
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
BIN=$OUT/store.race.test
IDENTITY=$OUT/identity.txt

allowed_resume_path() {
	case "$1" in
		scripts/store-race/run.sh|scripts/store-race/run_test.sh) return 0 ;;
		*) return 1 ;;
	esac
}

if [[ ${RESUME:-0} != 1 && -n "$(find "$OUT" -mindepth 1 -maxdepth 1 -print -quit)" ]]; then
	echo "refusing to overwrite existing evidence directory: $OUT" >&2
	exit 1
fi

cd "$ROOT/internal/store" || exit 1
if [[ ${RESUME:-0} == 1 ]]; then
	[[ -s "$BIN" && -s "$IDENTITY" && -s "$OUT/tests.txt" ]] || {
		echo "incomplete evidence directory: $OUT" >&2
		exit 1
	}
	recorded_head=$(sed -n 's/^head=//p' "$IDENTITY")
	recorded_tree=$(sed -n 's/^tree=//p' "$IDENTITY")
	[[ -n "$recorded_head" && "$recorded_tree" == "$(git -C "$ROOT" rev-parse "$recorded_head^{tree}" 2>/dev/null)" ]] || {
		echo "recorded source identity is invalid: $OUT" >&2
		exit 1
	}
	while IFS= read -r path; do
		[[ -z "$path" ]] || allowed_resume_path "$path" || {
			echo "relevant source identity differs: $path" >&2
			exit 1
		}
	done < <({ git -C "$ROOT" diff --name-only "$recorded_head"; git -C "$ROOT" ls-files --others --exclude-standard; } | sort -u)
	[[ "$(shasum -a 256 "$BIN" | awk '{print $1}')" == "$(sed -n 's/^binary_sha256=//p' "$IDENTITY")" ]] || {
		echo "race binary identity differs; use a new evidence directory: $OUT" >&2
		exit 1
	}
	grep -q " chunk=$CHUNK " "$OUT/plan.txt" || {
		echo "chunk size differs; use a new evidence directory: $OUT" >&2
		exit 1
	}
	manifest_tmp=$(mktemp "$OUT/.manifest.XXXXXX") || exit 1
	listed_tmp=$(mktemp "$OUT/.listed.XXXXXX") || { rm -f "$manifest_tmp"; exit 1; }
	trap 'rm -f "$manifest_tmp" "$listed_tmp"' EXIT
	"$BIN" -test.list '.*' | grep -E '^(Test|Fuzz|Example)' >"$listed_tmp" || exit 1
	cmp -s "$OUT/tests.txt" "$listed_tmp" || {
		echo "test census differs from retained binary: $OUT" >&2
		exit 1
	}
else
	while IFS= read -r entry; do
		path=${entry:3}
		allowed_resume_path "$path" || {
			echo "refusing to compile race binary from dirty source: $path" >&2
			exit 1
		}
	done < <(git -C "$ROOT" status --porcelain --untracked-files=all)
	(cd "$ROOT" && go test -race -c -o "$BIN" ./internal/store) || exit 1
	"$BIN" -test.list '.*' | grep -E '^(Test|Fuzz|Example)' >"$OUT/tests.txt" || exit 1
	printf 'root=%s\nhead=%s\ntree=%s\nbinary_sha256=%s\n' \
		"$ROOT" "$(git -C "$ROOT" rev-parse HEAD)" "$(git -C "$ROOT" rev-parse HEAD^{tree})" \
		"$(shasum -a 256 "$BIN" | awk '{print $1}')" >"$IDENTITY"
	split -l "$CHUNK" -a 3 -d "$OUT/tests.txt" "$OUT/chunk."
fi
chunks=("$OUT"/chunk.[0-9][0-9][0-9])
total=$(wc -l <"$OUT/tests.txt" | tr -d ' ')
expected_chunks=$(( (total + CHUNK - 1) / CHUNK ))
[[ ${#chunks[@]} -eq $expected_chunks ]] || {
	echo "chunk manifest count differs: have ${#chunks[@]}, want $expected_chunks" >&2
	exit 1
}
if [[ ${RESUME:-0} == 1 ]]; then
	: >"$manifest_tmp"
	for i in "${!chunks[@]}"; do
		name=$(basename "${chunks[$i]}")
		[[ "$name" == "chunk.$(printf '%03d' "$i")" ]] || {
			echo "unexpected chunk identity: $name" >&2
			exit 1
		}
		cat "${chunks[$i]}" >>"$manifest_tmp"
	done
	cmp -s "$OUT/tests.txt" "$manifest_tmp" || {
		echo "chunk manifest does not exactly cover test census: $OUT" >&2
		exit 1
	}
fi
if [[ ${RESUME:-0} != 1 ]]; then
	echo "tests=$total chunks=${#chunks[@]} chunk=$CHUNK timeout=$TIMEOUT" | tee "$OUT/plan.txt"
fi

if [[ $# -gt 0 ]]; then
	selected=()
	for n in "$@"; do
		c=
		[[ $n =~ ^[0-9]+$ ]] && c=$OUT/chunk.$(printf '%03d' "$((10#$n))")
		if [[ ! -f $c ]]; then
			echo "no chunk $n (have 0..$((${#chunks[@]} - 1)))" >&2
			exit 1
		fi
		selected+=("$c")
	done
else
	selected=("${chunks[@]}")
fi

status=0
for c in "${selected[@]}"; do
	name=$(basename "$c")
	if [[ -e "$OUT/$name.log" ]]; then
		if [[ ${RESUME:-0} == 1 ]]; then
			want=$(wc -l <"$c" | tr -d ' ')
			[[ -s "$OUT/$name.log" ]] || { echo "empty retained log: $name" >&2; status=1; continue; }
			row_count=$(awk -v n="$name" '$1 == n { count++ } END { print count+0 }' "$OUT/summary.tsv")
			[[ $row_count -eq 1 ]] || { echo "summary row count differs: $name" >&2; status=1; continue; }
			row=$(awk -v n="$name" '$1 == n { print }' "$OUT/summary.tsv") || {
				echo "missing summary for retained chunk: $name" >&2; status=1; continue
			}
			if ! awk -v want="$want" 'BEGIN { FS="\t" }
				$2 == "tests=" want && $4 == "fail=0" && $6 == "races=0" &&
				$8 == "rc=0" && $9 == "complete=yes" {
					split($3, p, "="); split($5, s, "=");
					if (p[2] + s[2] == want) ok=1
				} END { exit !ok }' <<<"$row"; then
				echo "invalid retained chunk evidence: $name" >&2; status=1; continue
			fi
			actual_tmp=$(mktemp "$OUT/.actual.XXXXXX") || exit 1
			awk '/^--- (PASS|FAIL|SKIP): / { print $3 }' "$OUT/$name.log" >"$actual_tmp"
			if ! cmp -s "$c" "$actual_tmp"; then
				echo "retained log identities differ: $name" >&2; rm -f "$actual_tmp"; status=1; continue
			fi
			pass=$(grep -c '^--- PASS: ' "$OUT/$name.log" || true)
			fail=$(grep -c '^--- FAIL: ' "$OUT/$name.log" || true)
			skip=$(grep -c '^--- SKIP: ' "$OUT/$name.log" || true)
			races=$(grep -c '^WARNING: DATA RACE' "$OUT/$name.log" || true)
			if ! awk -v want="$want" -v pass="$pass" -v fail="$fail" -v skip="$skip" -v races="$races" 'BEGIN { FS="\t" }
				$2 == "tests=" want && $3 == "pass=" pass && $4 == "fail=" fail &&
				$5 == "skip=" skip && $6 == "races=" races { ok=1 } END { exit !ok }' <<<"$row"; then
				echo "retained log counts differ: $name" >&2; rm -f "$actual_tmp"; status=1; continue
			fi
			rm -f "$actual_tmp"
			continue
		fi
		echo "refusing to overwrite existing chunk evidence: $OUT/$name.log" >&2
		status=1
		continue
	fi
	want=$(wc -l <"$c" | tr -d ' ')
	pattern="^($(paste -sd'|' "$c"))\$"
	start=$(date +%s)
	"$BIN" -test.run "$pattern" -test.count=1 -test.timeout "$TIMEOUT" -test.v >"$OUT/$name.log" 2>&1
	rc=$?
	wall=$(($(date +%s) - start))
	pass=$(grep -c '^--- PASS: ' "$OUT/$name.log")
	fail=$(grep -c '^--- FAIL: ' "$OUT/$name.log")
	skip=$(grep -c '^--- SKIP: ' "$OUT/$name.log")
	races=$(grep -c '^WARNING: DATA RACE' "$OUT/$name.log" || true)
	ok=yes
	[[ $rc -ne 0 || $fail -ne 0 || $races -ne 0 || $((pass + fail + skip)) -ne $want ]] && ok=no
	[[ $ok == no ]] && status=1
	printf '%s\ttests=%s\tpass=%s\tfail=%s\tskip=%s\traces=%s\twall=%ss\trc=%s\tcomplete=%s\n' \
		"$name" "$want" "$pass" "$fail" "$skip" "$races" "$wall" "$rc" "$ok" | tee -a "$OUT/summary.tsv"
done
exit $status
