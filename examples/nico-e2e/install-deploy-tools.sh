#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)

# shellcheck disable=SC1091
. "$example_dir/versions.env"

VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

vm_cmd shell site-controller-1 -- sudo apt-get update
vm_cmd shell site-controller-1 -- sudo env DEBIAN_FRONTEND=noninteractive \
  apt-get install -y git jq openssh-client

work_dir=$(mktemp -d)
trap 'rm -rf "$work_dir"' EXIT

curl -fsSL "https://get.helm.sh/helm-${HELM_VERSION}-linux-amd64.tar.gz" \
  -o "$work_dir/helm.tar.gz"
echo "$HELM_SHA256  $work_dir/helm.tar.gz" | sha256sum -c -
tar -xzf "$work_dir/helm.tar.gz" -C "$work_dir"
vm_cmd shell site-controller-1 -- tee /tmp/nico-e2e-helm \
  <"$work_dir/linux-amd64/helm" >/dev/null
vm_cmd shell site-controller-1 -- chmod 0755 /tmp/nico-e2e-helm
vm_cmd shell site-controller-1 -- sudo mv -f /tmp/nico-e2e-helm /usr/local/bin/helm

curl -fsSL \
  "https://github.com/helmfile/helmfile/releases/download/${HELMFILE_VERSION}/helmfile_${HELMFILE_VERSION#v}_linux_amd64.tar.gz" \
  -o "$work_dir/helmfile.tar.gz"
echo "$HELMFILE_SHA256  $work_dir/helmfile.tar.gz" | sha256sum -c -
tar -xzf "$work_dir/helmfile.tar.gz" -C "$work_dir" helmfile
vm_cmd shell site-controller-1 -- tee /tmp/nico-e2e-helmfile \
  <"$work_dir/helmfile" >/dev/null
vm_cmd shell site-controller-1 -- chmod 0755 /tmp/nico-e2e-helmfile
vm_cmd shell site-controller-1 -- sudo mv -f /tmp/nico-e2e-helmfile /usr/local/bin/helmfile

vm_cmd shell site-controller-1 -- helm version --short
vm_cmd shell site-controller-1 -- helmfile version
