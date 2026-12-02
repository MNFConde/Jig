#!/usr/bin/env bash
set -euo pipefail

JIG_BIN="${1:-./bin/jig}"
WORK="$(mktemp -d)"
DB="$WORK/state.db"
TASK="$WORK/work"
mkdir -p "$TASK"
cp examples/model-two-step.json "$WORK/workflow.json"
printf 'Acceptance marker: JIG_MODEL_TOOL_OK\n' > "$TASK/acceptance-input.txt"

"$JIG_BIN" --db "$DB" workflow publish "$WORK/workflow.json"
"$JIG_BIN" --db "$DB" session create --workdir "$TASK" > "$WORK/session.json"
SESSION="$(jq -r .session_id "$WORK/session.json")"
"$JIG_BIN" --db "$DB" session add --session "$SESSION" --revision 0 --text 'Inspect the input, run the configured test, ask the review specialist, and record completion.'

# Each invocation is a separate process. Capture events, outputs, and command results.
"$JIG_BIN" --db "$DB" session step --session "$SESSION" --revision 1 2>> "$WORK/model.log" | tee "$WORK/step-1.json"
test "$(jq -r .status "$WORK/step-1.json")" = paused
REVISION="$(jq -r .revision "$WORK/step-1.json")"
"$JIG_BIN" --db "$DB" session resume --session "$SESSION" --revision "$REVISION" 2>> "$WORK/model.log" | tee "$WORK/step-2.json"
"$JIG_BIN" --db "$DB" session status --session "$SESSION"
"$JIG_BIN" --db "$DB" session events --session "$SESSION" --format jsonl | tee "$WORK/events.jsonl"
grep -q '"status":"completed"' "$WORK/step-2.json"
test "$(jq -s '[.[] | select(.type == "plan")] | length' "$WORK/events.jsonl")" = 1
test "$(jq -s '[.[] | select(.type == "split")] | length' "$WORK/events.jsonl")" = 1
test "$(jq -s '[.[] | select(.type == "step_completed")] | length' "$WORK/events.jsonl")" = 2
test "$(jq -s '[.[] | select(.type == "command" and .data.result.exit_code == 0 and (.data.result.stdout | contains("TEST_OK: Acceptance marker: JIG_MODEL_TOOL_OK")))] | length' "$WORK/events.jsonl")" = 2
test "$(jq -s '[.[] | select(.type == "phase" and .node_id == "record" and (.data.agent_response | length) > 0)] | length' "$WORK/events.jsonl")" = 2
grep -q 'tool=read_file' "$WORK/model.log"
grep -q 'jig specialist call completed.*node_id=review' "$WORK/model.log"
printf 'read_file calls: %s\n' "$(grep -c 'tool=read_file' "$WORK/model.log")"
printf 'review specialist calls: %s\n' "$(grep -c 'agent=jig_review_specialist' "$WORK/model.log")"
cat "$TASK/acceptance-artifact.txt"
test -s "$TASK/acceptance-artifact.txt"
printf 'Run directory: %s\n' "$WORK"
