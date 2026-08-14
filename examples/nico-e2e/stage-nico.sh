#!/bin/sh
set -eu

if [ "$#" -ne 1 ]; then
  echo "usage: $0 /path/to/infra-controller" >&2
  exit 2
fi

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)

# shellcheck disable=SC1091
. "$example_dir/versions.env"

VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
source_dir=$(CDPATH= cd -- "$1" && pwd)

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

actual_revision=$(git -C "$source_dir" rev-parse HEAD)
if [ "$actual_revision" != "$NICO_GIT_REVISION" ]; then
  echo "infra-controller is at $actual_revision, expected $NICO_GIT_REVISION" >&2
  exit 1
fi
for required_path in helm-prereqs/setup.sh helm/Chart.yaml; do
  if [ ! -e "$source_dir/$required_path" ]; then
    echo "infra-controller checkout is incomplete: missing $required_path" >&2
    exit 1
  fi
done

vm_cmd shell site-controller-1 -- sudo rm -rf /opt/nico/src
vm_cmd shell site-controller-1 -- sudo install -d -o vm -g vm -m 0755 /opt/nico/src
tar -C "$source_dir" --exclude=.git -cf - . |
  vm_cmd shell site-controller-1 -- tar -xf - -C /opt/nico/src
printf '%s\n' "$actual_revision" |
  vm_cmd shell site-controller-1 -- sudo tee /opt/nico/SOURCE_REVISION >/dev/null
