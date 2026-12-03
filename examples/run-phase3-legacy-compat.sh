#!/usr/bin/env bash
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
legacy_commit=b7b77048ed6abce7c3a058fdd4242fb5114d8e66
root=$(mktemp -d /tmp/jig-phase3-compat.XXXXXX)
legacy_src="$root/legacy-src"
mkdir -p "$legacy_src" "$root/workdir"

git -C "$repo" archive "$legacy_commit" | tar -x -C "$legacy_src"
(cd "$legacy_src" && go build -o "$root/jig-stage2" ./cmd/jig)
db="$root/state.db"
legacy="$root/jig-stage2"

"$legacy" --db "$db" workflow publish "$legacy_src/examples/two-step.json" > "$root/legacy-publish.json"
"$legacy" --db "$db" session create --workdir "$root/workdir" > "$root/session-created.json"
session_id=$(jq -er .session_id "$root/session-created.json")
"$legacy" --db "$db" session add --session "$session_id" --revision 0 --text 'Prepare a small verified change' > /dev/null
"$legacy" --db "$db" session step --session "$session_id" --revision 1 > "$root/legacy-paused.json"

expected_version=sha256:9580828396007ea7cfee27fb1e14743c6e47ffd0907eaa35a451acdd7307c54a
actual_version=$(jq -er .workflow_version "$root/legacy-paused.json")
[[ "$actual_version" == "$expected_version" ]] || { echo "unexpected stage 2 workflow version: $actual_version" >&2; exit 1; }
[[ $(jq -er .status "$root/legacy-paused.json") == paused ]] || { echo 'stage 2 session did not pause' >&2; exit 1; }
[[ $(wc -l < "$root/workdir/checks.log") -eq 1 ]] || { echo 'stage 2 action count was not one' >&2; exit 1; }

# When supplied, exercise the extracted candidate package; otherwise build the
# current source. Both cases use a distinct process from the stage 2 program.
if [[ -n ${JIG_CANDIDATE_BINARY:-} ]]; then
  current=$(cd "$(dirname "$JIG_CANDIDATE_BINARY")" && pwd)/$(basename "$JIG_CANDIDATE_BINARY")
  [[ -x "$current" ]] || { echo "candidate binary is not executable: $current" >&2; exit 1; }
else
  current="$root/jig-current"
  (cd "$repo" && go build -o "$current" ./cmd/jig)
fi
jq '.steps = ["Unrelated active workflow"]' "$repo/examples/two-step.json" > "$root/other-workflow.json"
"$current" --db "$db" workflow publish "$root/other-workflow.json" > "$root/other-publish.json"
other_version=$(jq -er .workflow_version "$root/other-publish.json")
[[ "$other_version" != "$expected_version" ]] || { echo 'published workflow did not change the active version' >&2; exit 1; }

# A fresh CLI process must retain the legacy session's binding and execute its second step.
"$current" --db "$db" session status --session "$session_id" > "$root/status-before.json"
jq -e --arg version "$expected_version" '.status == "paused" and .revision == 2 and .workflow_version == $version' "$root/status-before.json" > /dev/null
"$current" --db "$db" session resume --session "$session_id" --revision 2 > "$root/resumed.json"
jq -e --arg version "$expected_version" '.status == "completed" and .revision == 3 and .workflow_version == $version' "$root/resumed.json" > /dev/null

"$current" --db "$db" session events --session "$session_id" --format jsonl > "$root/events.jsonl"
[[ $(jq -s '[.[] | select(.type == "command")] | length' "$root/events.jsonl") -eq 2 ]] || { echo 'expected exactly two persisted command actions' >&2; exit 1; }
jq -se 'any(.[]; .type == "command" and .step == 2 and .data.step_title == "Second change")' "$root/events.jsonl" > /dev/null
[[ $(wc -l < "$root/workdir/checks.log") -eq 2 ]] || { echo 'expected exactly two command side effects' >&2; exit 1; }

set +e
"$current" --db "$db" session resume --session "$session_id" --revision 2 > "$root/stale-revision.json" 2> "$root/stale-revision.err"
stale_exit=$?
set -e
[[ $stale_exit -eq 3 ]] || { echo "stale revision exit=$stale_exit, expected 3" >&2; exit 1; }
jq -e '.error.code == "conflict"' "$root/stale-revision.json" > /dev/null

printf 'phase 3.8 compatibility check passed\n'
printf 'session_id=%s\nlegacy_version=%s\nnew_active_version=%s\nchecks=%s\nartifacts=%s\n' \
  "$session_id" "$expected_version" "$other_version" "$(wc -l < "$root/workdir/checks.log" | tr -d ' ')" "$root"
