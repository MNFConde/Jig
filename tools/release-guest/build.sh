#!/usr/bin/env bash
# Build a small Linux test guest around the actual candidate archive.
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: $0 LINUX_ARCHIVE OUTPUT_DIR" >&2
  exit 2
fi
archive=$(realpath "$1")
output=$(mkdir -p "$2" && cd "$2" && pwd)
repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
kernel=''
for pattern in 'vmlinuz-*-generic' 'vmlinuz-*'; do
  while IFS= read -r candidate; do
    candidate_version=${candidate##*/vmlinuz-}
    if [ -f "/lib/modules/$candidate_version/modules.dep" ]; then
      kernel=$candidate
      break
    fi
  done < <(find /boot -maxdepth 1 -name "$pattern" -type f | sort -Vr)
  [ -z "$kernel" ] || break
done
if [ -z "$kernel" ]; then
  echo 'a Linux kernel image is required in /boot' >&2
  exit 1
fi
version=${kernel##*/vmlinuz-}
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage"/{bin,dev,proc,sys,tmp,modules,jig-ci/remote-sub}
cp "${JIG_GUEST_BUSYBOX:-/bin/busybox}" "$stage/bin/busybox"
if ldd "$stage/bin/busybox" 2>&1 | grep -q '=>'; then
  echo '/bin/busybox must be the statically linked busybox-static package' >&2
  exit 1
fi
ln -s busybox "$stage/bin/sh"
tar -xzf "$archive" -C "$stage" jig
if ldd "$stage/jig" 2>&1 | grep -q '=>'; then
  echo 'the Linux guest needs the statically linked candidate package' >&2
  exit 1
fi

python3 - "$repo/examples/two-step.json" "$stage/workflow.json" <<'PY'
import json
import sys
with open(sys.argv[1], encoding="utf-8") as source:
    workflow = json.load(source)
workflow["steps"] = ["Verify server work directory"]
for node in workflow["nodes"]:
    if node["kind"] == "command":
        node["argv"] = ["/bin/busybox", "sh", "-c", "uname -s; pwd"]
        node["timeout_ms"] = 15000
with open(sys.argv[2], "w", encoding="utf-8") as output:
    json.dump(workflow, output)
PY

cat > "$stage/init" <<'SH'
#!/bin/sh
set -e
export PATH=/bin
export HOME=/jig-ci
/bin/busybox --install -s /bin
mount -t proc proc /proc
mount -t sysfs sysfs /sys
mount -t devtmpfs devtmpfs /dev
SH

# Copy dependencies in modprobe's load order. Uncompress modules so BusyBox's
# insmod does not depend on the host distribution's module compression format.
module_list="$stage/module-list"
for module in virtio_pci virtio_net; do
  modprobe --set-version "$version" --show-depends "$module"
done | awk '/^insmod / && !seen[$2]++ {print $2}' > "$module_list"
index=0
while IFS= read -r module; do
  index=$((index + 1))
  target=$(printf '%03d.ko' "$index")
  case "$module" in
    *.zst) zstd -q -d -c "$module" > "$stage/modules/$target" ;;
    *.xz) xz -d -c "$module" > "$stage/modules/$target" ;;
    *.gz) gzip -d -c "$module" > "$stage/modules/$target" ;;
    *) cp "$module" "$stage/modules/$target" ;;
  esac
  printf 'insmod /modules/%s || exit 1\n' "$target" >> "$stage/init"
done < "$module_list"
rm "$module_list"

cat >> "$stage/init" <<'SH'
ifconfig lo 127.0.0.1 up
ifconfig eth0 10.0.2.15 netmask 255.255.255.0 up
cd /jig-ci
/jig --db /jig-ci/state.db workflow publish /workflow.json
exec /jig --db /jig-ci/state.db serve --listen 0.0.0.0:8080
SH
chmod +x "$stage/init"

# The kernel opens /dev/console before the init script can mount devtmpfs.
sudo mknod "$stage/dev/console" c 5 1
if [ -r "$kernel" ]; then
  cp "$kernel" "$output/vmlinuz"
else
  sudo cat "$kernel" > "$output/vmlinuz"
fi
(cd "$stage" && find . -print0 | cpio --null -o --format=newc --quiet | gzip -9 > "$output/initrd.cpio.gz")
printf 'kernel=%s\narchive=%s\n' "$version" "$archive" > "$output/build-info.txt"
printf 'Linux guest built using kernel %s\n' "$version"
