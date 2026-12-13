#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)
build_script="$script_dir/build.sh"
test_dir=$(mktemp -d "${TMPDIR:-/tmp}/jig-crush-build-test.XXXXXX")
trap 'rm -rf -- "$test_dir"' EXIT INT TERM

git -C "$test_dir" init -q -b main source
git -C "$test_dir/source" config user.name 'Crush build test'
git -C "$test_dir/source" config user.email 'crush-build-test@example.invalid'
printf 'module example.invalid/crushfixture\n\ngo 1.20\n' > "$test_dir/source/go.mod"
printf 'package main\nfunc main() {}\n' > "$test_dir/source/main.go"
git -C "$test_dir/source" add go.mod main.go
git -C "$test_dir/source" commit -qm 'upstream baseline'
upstream_sha=$(git -C "$test_dir/source" rev-parse HEAD)
printf '\n// fork change\n' >> "$test_dir/source/main.go"
git -C "$test_dir/source" add main.go
git -C "$test_dir/source" commit -qm 'fork change'
fork_sha=$(git -C "$test_dir/source" rev-parse HEAD)
printf '\n// later commit for invalid ancestry case\n' >> "$test_dir/source/main.go"
git -C "$test_dir/source" add main.go
git -C "$test_dir/source" commit -qm 'later upstream commit'
later_sha=$(git -C "$test_dir/source" rev-parse HEAD)

# This uncommitted file must not enter or be changed by the scratch build.
printf 'leave me alone\n' > "$test_dir/source/dirty.txt"
git -C "$test_dir/source" status --porcelain > "$test_dir/status.before"
mkdir -p "$test_dir/bin"
cat > "$test_dir/bin/fake-go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
out=''
while (($#)); do
    if [[ "$1" == -o ]]; then
        out=$2
        shift 2
    else
        shift
    fi
done
git rev-parse HEAD > "$out"
git remote get-url origin >> "$out"
git remote get-url upstream >> "$out"
EOF
chmod +x "$test_dir/bin/fake-go"

write_lock() {
    cat > "$test_dir/test-lock.env" <<EOF
CRUSH_FORK_URL=$test_dir/fork.git
CRUSH_UPSTREAM_URL=$test_dir/upstream.git
CRUSH_FORK_SHA=$fork_sha
CRUSH_UPSTREAM_SHA=$1
CRUSH_BUILD_PACKAGE=.
EOF
}

write_lock "$upstream_sha"
GO="$test_dir/bin/fake-go" bash "$build_script" --source "$test_dir/source" --offline \
    --lock "$test_dir/test-lock.env" --output "$test_dir/output/crush"
[[ "$(sed -n '1p' "$test_dir/output/crush")" == "$fork_sha" ]]
[[ "$(sed -n '2p' "$test_dir/output/crush")" == "$test_dir/fork.git" ]]
[[ "$(sed -n '3p' "$test_dir/output/crush")" == "$test_dir/upstream.git" ]]
[[ "$(git -C "$test_dir/source" status --porcelain)" == "$(cat "$test_dir/status.before")" ]]
[[ -f "$test_dir/source/dirty.txt" ]]
if GO="$test_dir/bin/fake-go" bash "$build_script" --offline --lock "$test_dir/test-lock.env" \
    --output "$test_dir/no-source" >"$test_dir/no-source.log" 2>&1; then
    printf 'expected --offline without --source to fail\n' >&2
    exit 1
fi
grep -q -- '--offline requires --source' "$test_dir/no-source.log"

# A broken ancestry pin must fail and leave an existing artifact untouched.
printf 'preserve old output\n' > "$test_dir/output/crush"
if write_lock "$later_sha"; GO="$test_dir/bin/fake-go" bash "$build_script" --source "$test_dir/source" --offline \
    --lock "$test_dir/test-lock.env" --output "$test_dir/output/crush" >"$test_dir/failure.log" 2>&1; then
    printf 'expected invalid ancestry to fail\n' >&2
    exit 1
fi
grep -q 'not an ancestor' "$test_dir/failure.log"
[[ "$(cat "$test_dir/output/crush")" == 'preserve old output' ]]

printf 'Crush build script tests passed\n'
