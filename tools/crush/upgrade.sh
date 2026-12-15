#!/usr/bin/env bash
set -Eeuo pipefail

usage() {
  cat <<'USAGE'
Usage: upgrade.sh REPO BASE HEAD CANDIDATE [-- COMMAND [ARG ...]]

Try merging an upstream candidate into HEAD in a temporary clone, check the
patch budget against CANDIDATE, then run an optional regression command there.
REPO must have BASE and HEAD available. If CANDIDATE is not available locally,
an `upstream` remote must be configured.
USAGE
}

if [[ ${1:-} == "-h" || ${1:-} == "--help" ]]; then
  usage
  exit 0
fi
if (( $# < 4 )); then
  usage >&2
  exit 2
fi

repo=$1
base=$2
head_ref=$3
candidate=$4
shift 4
if (( $# > 0 )); then
  if [[ $1 != "--" ]]; then
    printf 'Expected -- before the regression command.\n' >&2
    usage >&2
    exit 2
  fi
  shift
fi

script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo=$(cd -- "$repo" && pwd)
git -C "$repo" rev-parse --is-inside-work-tree >/dev/null

base_sha=$(git -C "$repo" rev-parse --verify "${base}^{commit}")
head_sha=$(git -C "$repo" rev-parse --verify "${head_ref}^{commit}")
if ! git -C "$repo" merge-base --is-ancestor "$base_sha" "$head_sha"; then
  printf 'BASE %s is not an ancestor of HEAD %s.\n' "$base_sha" "$head_sha" >&2
  exit 2
fi

tmp_root=$(mktemp -d "${TMPDIR:-/tmp}/jig-crush-upgrade.XXXXXX")
cleanup() {
  rm -rf -- "$tmp_root"
}
trap cleanup EXIT INT TERM
trial_repo="$tmp_root/repo"

git clone --quiet --shared --no-checkout "$repo" "$trial_repo"
candidate_sha=$(git -C "$repo" rev-parse --verify "${candidate}^{commit}" 2>/dev/null || true)
if [[ -z $candidate_sha ]]; then
  upstream_url=$(git -C "$repo" remote get-url upstream 2>/dev/null || true)
  if [[ -z $upstream_url ]]; then
    printf 'CANDIDATE %s is unavailable and REPO has no upstream remote.\n' "$candidate" >&2
    exit 2
  fi
  git -C "$trial_repo" remote add upstream "$upstream_url"
  if git -C "$trial_repo" fetch --quiet --no-tags upstream "$candidate"; then
    candidate_sha=$(git -C "$trial_repo" rev-parse --verify 'FETCH_HEAD^{commit}')
  else
    git -C "$trial_repo" fetch --quiet --no-tags upstream || {
      printf 'Could not fetch candidate %s from upstream.\n' "$candidate" >&2
      exit 2
    }
    candidate_sha=$(git -C "$trial_repo" rev-parse --verify "${candidate}^{commit}" 2>/dev/null || true)
    if [[ -z $candidate_sha ]]; then
      printf 'Candidate %s was fetched but could not be resolved.\n' "$candidate" >&2
      exit 2
    fi
  fi
fi
# Shallow clones may omit commits reachable only through FETCH_HEAD.
if ! git -C "$trial_repo" cat-file -e "${candidate_sha}^{commit}" 2>/dev/null; then
  git -C "$trial_repo" fetch --quiet --no-tags "$repo" "$candidate_sha"
fi
if ! git -C "$trial_repo" merge-base --is-ancestor "$base_sha" "$candidate_sha"; then
  printf 'CANDIDATE %s does not descend from BASE %s.\n' "$candidate_sha" "$base_sha" >&2
  exit 2
fi

git -C "$trial_repo" checkout --quiet --detach "$head_sha"
git -C "$trial_repo" config user.name 'Jig Upgrade Trial'
git -C "$trial_repo" config user.email 'jig-upgrade-trial@localhost'
if git -C "$trial_repo" merge --no-commit --no-ff "$candidate_sha"; then
  if ! git -C "$trial_repo" rev-parse --quiet --verify MERGE_HEAD >/dev/null; then
    merge_sha=$(git -C "$trial_repo" rev-parse HEAD)
    printf 'Candidate is already integrated. Trial commit %s\n' "$merge_sha"
  else
    git -C "$trial_repo" commit --quiet -m "Trial upstream upgrade ${candidate_sha}"
    merge_sha=$(git -C "$trial_repo" rev-parse HEAD)
    printf 'Trial merge succeeded: %s\n' "$merge_sha"
  fi
else
  printf 'Trial merge has conflicts. Unmerged paths follow.\n' >&2
  git -C "$trial_repo" status --short >&2
  git -C "$trial_repo" diff --name-only --diff-filter=U >&2
  exit 1
fi

budget_script="$script_dir/budget.py"
if [[ ! -f $budget_script ]]; then
  printf 'Patch budget tool not found: %s\n' "$budget_script" >&2
  exit 2
fi
python3 "$budget_script" "$trial_repo" "$candidate_sha" "$merge_sha"

if (( $# > 0 )); then
  printf 'Running regression command in the temporary repository: '
  printf '%q ' "$@"
  printf '\n'
  (cd -- "$trial_repo" && JIG_TRIAL_REPO="$PWD" "$@")
fi
