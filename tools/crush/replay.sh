#!/usr/bin/env bash
# Invoked by upgrade.sh inside its disposable trial checkout.
set -euo pipefail
tools=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
[[ "${JIG_TRIAL_REPO:-}" == "$PWD" && "$(git rev-parse --show-toplevel)" == "$PWD" && -f internal/agent/agent.go ]]
git apply --check "$tools/text-only.patch" "$tools/native.patch"
git apply "$tools/text-only.patch" "$tools/native.patch"
cp -R "$tools/overlay/internal/." internal/
git add internal
git commit -qm 'test: 试放工作流宿主和终端补丁'
git diff --stat HEAD^ HEAD
python3 "$tools/budget.py" . HEAD^ HEAD
go test -run 'TestJig|TestPermission|TestQuestion' ./internal/ui/model
go test ./internal/jigwire
go build -o ./crush-trial .
(cd "$tools/../.." && go build -o "$OLDPWD/jig-host-trial" ./cmd/jig-host)
for probe in host_smoke coding_smoke native_smoke fault_smoke; do
  python3 -Bu "$tools/../crushprobe/$probe.py" "$PWD/crush-trial" "$PWD/jig-host-trial"
done
