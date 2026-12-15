#!/usr/bin/env bash
set -Eeuo pipefail

tools_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
tmp_root=$(mktemp -d "${TMPDIR:-/tmp}/jig-crush-upgrade-test.XXXXXX")
trap 'rm -rf -- "$tmp_root"' EXIT INT TERM

mkdir -p "$tmp_root/tools"
cp "$tools_dir/upgrade.sh" "$tmp_root/tools/upgrade.sh"
cat > "$tmp_root/tools/budget.py" <<'PY'
import os
import subprocess
import sys

repo, base, head = sys.argv[1:]
for revision in (base, head):
    subprocess.run(["git", "-C", repo, "cat-file", "-e", f"{revision}^{{commit}}"], check=True)
parents = subprocess.check_output(
    ["git", "-C", repo, "rev-list", "--parents", "-n", "1", head], text=True
).strip().split()[1:]
with open(os.environ["BUDGET_LOG"], "w", encoding="utf-8") as stream:
    stream.write("\n".join((repo, base, head, *parents)))
PY
chmod +x "$tmp_root/tools/upgrade.sh"
export BUDGET_LOG="$tmp_root/budget-args"
mkdir -p "$tmp_root/empty-home"

configure_repo() {
  local path=$1
  git init --quiet "$path"
  git -C "$path" config user.name 'Upgrade Test'
  git -C "$path" config user.email 'upgrade-test@localhost'
}

success_repo="$tmp_root/success"
configure_repo "$success_repo"
printf 'base\n' > "$success_repo/shared.txt"
git -C "$success_repo" add shared.txt
git -C "$success_repo" commit --quiet -m base
base_sha=$(git -C "$success_repo" rev-parse HEAD)

git -C "$success_repo" switch --quiet -c fork
printf 'fork\n' > "$success_repo/fork.txt"
git -C "$success_repo" add fork.txt
git -C "$success_repo" commit --quiet -m fork
head_sha=$(git -C "$success_repo" rev-parse HEAD)

git -C "$success_repo" switch --quiet -c upstream-candidate "$base_sha"
printf 'upstream\n' > "$success_repo/upstream.txt"
git -C "$success_repo" add upstream.txt
git -C "$success_repo" commit --quiet -m upstream
candidate_sha=$(git -C "$success_repo" rev-parse HEAD)
git -C "$success_repo" switch --quiet fork

before_sha=$(git -C "$success_repo" rev-parse HEAD)
env HOME="$tmp_root/empty-home" GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
  "$tmp_root/tools/upgrade.sh" "$success_repo" "$base_sha" fork upstream-candidate \
  -- sh -c 'test -f fork.txt && test -f upstream.txt' > "$tmp_root/success.out"
test "$(git -C "$success_repo" rev-parse HEAD)" = "$before_sha"
test "$(git -C "$success_repo" status --porcelain)" = ""
test "$(sed -n '2p' "$BUDGET_LOG")" = "$candidate_sha"
test "$(sed -n '4p' "$BUDGET_LOG")" = "$head_sha"
test "$(sed -n '5p' "$BUDGET_LOG")" = "$candidate_sha"

# Equal final trees still need a real merge commit when MERGE_HEAD exists.
same_tree_repo="$tmp_root/same-tree"
configure_repo "$same_tree_repo"
printf 'base\n' > "$same_tree_repo/shared.txt"
git -C "$same_tree_repo" add shared.txt
git -C "$same_tree_repo" commit --quiet -m base
same_tree_base=$(git -C "$same_tree_repo" rev-parse HEAD)
git -C "$same_tree_repo" switch --quiet -c fork
printf 'same result\n' > "$same_tree_repo/result.txt"
git -C "$same_tree_repo" add result.txt
git -C "$same_tree_repo" commit --quiet -m fork
same_tree_head=$(git -C "$same_tree_repo" rev-parse HEAD)
git -C "$same_tree_repo" switch --quiet -c upstream-candidate "$same_tree_base"
printf 'same result\n' > "$same_tree_repo/result.txt"
git -C "$same_tree_repo" add result.txt
git -C "$same_tree_repo" commit --quiet -m upstream
same_tree_candidate=$(git -C "$same_tree_repo" rev-parse HEAD)
git -C "$same_tree_repo" switch --quiet fork
env HOME="$tmp_root/empty-home" GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
  "$tmp_root/tools/upgrade.sh" "$same_tree_repo" "$same_tree_base" fork upstream-candidate \
  > "$tmp_root/same-tree.out"
test "$(sed -n '2p' "$BUDGET_LOG")" = "$same_tree_candidate"
test "$(sed -n '4p' "$BUDGET_LOG")" = "$same_tree_head"
test "$(sed -n '5p' "$BUDGET_LOG")" = "$same_tree_candidate"

# The candidate exists only on the upstream remote. The fetched object must be
# identified from FETCH_HEAD, even when the source checkout has no such ref.
remote_repo="$tmp_root/remote-source"
configure_repo "$remote_repo"
printf 'base\n' > "$remote_repo/shared.txt"
git -C "$remote_repo" add shared.txt
git -C "$remote_repo" commit --quiet -m base
remote_base=$(git -C "$remote_repo" rev-parse HEAD)
git -C "$remote_repo" switch --quiet -c fork
printf 'fork\n' > "$remote_repo/fork.txt"
git -C "$remote_repo" add fork.txt
git -C "$remote_repo" commit --quiet -m fork
remote_head=$(git -C "$remote_repo" rev-parse HEAD)
git init --quiet --bare "$tmp_root/upstream.git"
git clone --quiet "$remote_repo" "$tmp_root/upstream-work"
git -C "$tmp_root/upstream-work" checkout --quiet --detach "$remote_base"
printf 'remote upstream\n' > "$tmp_root/upstream-work/upstream.txt"
git -C "$tmp_root/upstream-work" add upstream.txt
git -C "$tmp_root/upstream-work" -c user.name='Upgrade Test' \
  -c user.email='upgrade-test@localhost' commit --quiet -m upstream
remote_candidate=$(git -C "$tmp_root/upstream-work" rev-parse HEAD)
git -C "$tmp_root/upstream-work" push --quiet "$tmp_root/upstream.git" HEAD:refs/heads/candidate-branch
git -C "$remote_repo" remote add upstream "$tmp_root/upstream.git"
if git -C "$remote_repo" cat-file -e "$remote_candidate^{commit}" 2>/dev/null; then
  printf 'Remote-only candidate unexpectedly exists in source.\n' >&2
  exit 1
fi
git -C "$remote_repo" switch --quiet fork
env HOME="$tmp_root/empty-home" GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
  "$tmp_root/tools/upgrade.sh" "$remote_repo" "$remote_base" fork candidate-branch \
  -- sh -c 'test -f fork.txt && test -f upstream.txt' > "$tmp_root/remote.out"
test "$(sed -n '2p' "$BUDGET_LOG")" = "$remote_candidate"
test "$(sed -n '4p' "$BUDGET_LOG")" = "$remote_head"
test "$(sed -n '5p' "$BUDGET_LOG")" = "$remote_candidate"

# A shallow fork may have fetched the upstream SHA only into FETCH_HEAD.
shallow="$tmp_root/shallow"
git clone --quiet --depth=2 "file://$remote_repo" "$shallow"
git -C "$shallow" fetch --quiet "$tmp_root/upstream.git" candidate-branch
"$tmp_root/tools/upgrade.sh" "$shallow" "$remote_base" HEAD "$remote_candidate" \
  -- sh -c 'test -f fork.txt && test -f upstream.txt' > "$tmp_root/shallow.out"

conflict_repo="$tmp_root/conflict"
configure_repo "$conflict_repo"
printf 'base\n' > "$conflict_repo/shared.txt"
git -C "$conflict_repo" add shared.txt
git -C "$conflict_repo" commit --quiet -m base
conflict_base=$(git -C "$conflict_repo" rev-parse HEAD)
git -C "$conflict_repo" switch --quiet -c fork
printf 'fork\n' > "$conflict_repo/shared.txt"
git -C "$conflict_repo" commit --quiet -am fork
git -C "$conflict_repo" switch --quiet -c upstream-candidate "$conflict_base"
printf 'upstream\n' > "$conflict_repo/shared.txt"
git -C "$conflict_repo" commit --quiet -am upstream
conflict_candidate=$(git -C "$conflict_repo" rev-parse HEAD)
git -C "$conflict_repo" switch --quiet fork

if "$tmp_root/tools/upgrade.sh" "$conflict_repo" "$conflict_base" fork \
  "$conflict_candidate" > "$tmp_root/conflict.out" 2>&1; then
  printf 'Expected trial merge to report a conflict.\n' >&2
  exit 1
fi
grep -Eq 'Unmerged paths|shared.txt' "$tmp_root/conflict.out"
test "$(git -C "$conflict_repo" rev-parse HEAD)" = "$(git -C "$conflict_repo" rev-parse fork)"
test "$(git -C "$conflict_repo" status --porcelain)" = ""

printf 'upgrade.sh tests passed\n'
