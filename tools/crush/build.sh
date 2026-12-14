#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)
lock_file="$script_dir/lock.env"
source_repo=''
output_path='tmp/crush-build/crush'
offline=0
text_only=0

usage() {
    cat >&2 <<'EOF'
usage: build.sh [--source LOCAL_REPO] [--output FILE] [--lock FILE] [--offline] [--text-only]

Build the locked Crush fork in a disposable checkout. --source uses an existing
local repository without fetching Git remotes. --offline also disables Go
module and toolchain downloads, so the required dependencies must be cached.
EOF
}

while (($#)); do
    case "$1" in
        --source)
            (($# >= 2)) || { usage; exit 2; }
            source_repo=$2
            shift 2
            ;;
        --output)
            (($# >= 2)) || { usage; exit 2; }
            output_path=$2
            shift 2
            ;;
        --lock)
            (($# >= 2)) || { usage; exit 2; }
            lock_file=$2
            shift 2
            ;;
        --text-only) text_only=1; shift ;;
        --offline)
            offline=1
            shift
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            printf 'unknown argument: %s\n' "$1" >&2
            usage
            exit 2
            ;;
    esac
done

[[ -f "$lock_file" ]] || { printf 'lock file not found: %s\n' "$lock_file" >&2; exit 1; }

fork_url=''
upstream_url=''
fork_sha=''
upstream_sha=''
build_package=''
while IFS= read -r line || [[ -n "$line" ]]; do
    line=${line%$'\r'}
    [[ -z "$line" || "$line" == \#* ]] && continue
    [[ "$line" == *=* ]] || { printf 'invalid lock entry: %s\n' "$line" >&2; exit 1; }
    key=${line%%=*}
    value=${line#*=}
    case "$key" in
        CRUSH_FORK_URL) fork_url=$value ;;
        CRUSH_UPSTREAM_URL) upstream_url=$value ;;
        CRUSH_FORK_SHA) fork_sha=$value ;;
        CRUSH_UPSTREAM_SHA) upstream_sha=$value ;;
        CRUSH_BUILD_PACKAGE) build_package=$value ;;
        *) printf 'unknown lock key: %s\n' "$key" >&2; exit 1 ;;
    esac
done < "$lock_file"

[[ -n "$fork_url" && -n "$upstream_url" && -n "$build_package" ]] || {
    printf 'lock file must set both remote URLs and CRUSH_BUILD_PACKAGE\n' >&2
    exit 1
}
[[ "$fork_sha" =~ ^[0-9a-fA-F]{40}$ && "$upstream_sha" =~ ^[0-9a-fA-F]{40}$ ]] || {
    printf 'lock file must contain full 40-character fork and upstream commit SHAs\n' >&2
    exit 1
}

if [[ -n "$source_repo" ]]; then
    [[ -d "$source_repo" ]] || { printf 'local source repository not found: %s\n' "$source_repo" >&2; exit 1; }
    source_repo=$(cd "$source_repo" && pwd -P)
    git -C "$source_repo" rev-parse --git-dir >/dev/null 2>&1 || {
        printf 'source is not a Git repository: %s\n' "$source_repo" >&2
        exit 1
    }
fi
if ((offline)) && [[ -z "$source_repo" ]]; then
    printf '%s\n' '--offline requires --source LOCAL_REPO so Git will not access a remote' >&2
    exit 2
fi

output_parent=$(dirname "$output_path")
output_name=$(basename "$output_path")
mkdir -p "$output_parent"
output_parent=$(cd "$output_parent" && pwd -P)
output_path="$output_parent/$output_name"

work_dir=$(mktemp -d "${TMPDIR:-/tmp}/jig-crush-build.XXXXXX")
staged_output="$output_parent/.${output_name}.tmp.$$"
cleanup() {
    rm -rf -- "$work_dir"
    rm -f -- "$staged_output"
}
trap cleanup EXIT INT TERM
repo_dir="$work_dir/repo"

if [[ -n "$source_repo" ]]; then
    # A local clone copies committed objects only. Uncommitted user files remain untouched.
    git clone --no-hardlinks --no-checkout "$source_repo" "$repo_dir" >/dev/null
else
    git init -q "$repo_dir"
fi

# Give every scratch checkout the same explicit remote names and URLs.
while IFS= read -r remote_name; do
    [[ -n "$remote_name" ]] && git -C "$repo_dir" remote remove "$remote_name"
done < <(git -C "$repo_dir" remote)
git -C "$repo_dir" remote add origin "$fork_url"
git -C "$repo_dir" remote add upstream "$upstream_url"

if [[ -z "$source_repo" ]]; then
    git -C "$repo_dir" fetch --no-tags origin "$fork_sha"
    git -C "$repo_dir" fetch --no-tags upstream "$upstream_sha"
fi

for pin in "$upstream_sha" "$fork_sha"; do
    git -C "$repo_dir" cat-file -e "$pin^{commit}" 2>/dev/null || {
        if [[ -n "$source_repo" ]]; then
            printf 'pinned commit %s is missing from local source; fetch it first or use an online build\n' "$pin" >&2
        else
            printf 'pinned commit %s was not found in the configured remotes\n' "$pin" >&2
        fi
        exit 1
    }
done

if ! git -C "$repo_dir" merge-base --is-ancestor "$upstream_sha" "$fork_sha"; then
    printf 'upstream pin %s is not an ancestor of fork pin %s\n' "$upstream_sha" "$fork_sha" >&2
    exit 1
fi

git -C "$repo_dir" checkout --quiet --detach "$fork_sha"
mkdir -p "$(dirname "$staged_output")"
if ((text_only)); then
    git -C "$repo_dir" apply "$script_dir/text-only.patch"
    git -C "$repo_dir" apply "$script_dir/native.patch"
    cp -R "$script_dir/overlay/internal/." "$repo_dir/internal/"
    printf 'applied Jig text-only v1 restriction\n'
fi
go_bin=${GO:-go}
if ((offline)); then
    (cd "$repo_dir" && GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local "$go_bin" build -trimpath -o "$staged_output" "$build_package")
else
    (cd "$repo_dir" && "$go_bin" build -trimpath -o "$staged_output" "$build_package")
fi
[[ -f "$staged_output" ]] || { printf 'Go build did not create output: %s\n' "$staged_output" >&2; exit 1; }
chmod +x "$staged_output"
mv -f -- "$staged_output" "$output_path"
printf 'origin: %s\nupstream: %s\n' "$fork_url" "$upstream_url"
printf 'built Crush %s from upstream base %s\noutput: %s\n' "$fork_sha" "$upstream_sha" "$output_path"
