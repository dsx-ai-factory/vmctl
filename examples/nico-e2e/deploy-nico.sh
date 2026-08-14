#!/bin/sh
set -eu

if [ "$#" -ne 1 ]; then
  echo "usage: NICO_IMAGE_REGISTRY=registry/repository NICO_CORE_IMAGE_TAG=tag $0 /path/to/infra-controller" >&2
  exit 2
fi
: "${NICO_IMAGE_REGISTRY:?set NICO_IMAGE_REGISTRY to the registry/repository prefix}"
: "${NICO_CORE_IMAGE_TAG:?set NICO_CORE_IMAGE_TAG to the NICo Core image tag}"

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/verify-control-plane.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/install-deploy-tools.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/stage-nico.sh" "$1"

for file in metallb.yaml nico-core.yaml vault.yaml; do
  vm_cmd shell site-controller-1 -- sudo install -d -o vm -g vm -m 0755 /opt/nico/lab-values
  vm_cmd shell site-controller-1 -- tee "/opt/nico/lab-values/$file" <"$example_dir/values/$file" >/dev/null
done

# The upstream prerequisite chart enables REST and Flow database resources in
# its default values even when their deployments are skipped. Keep this first
# milestone internally consistent and give the site a deterministic identity.
vm_cmd shell site-controller-1 -- sh -s <<'PATCH_PREREQUISITES'
set -eu
sed -i \
  -e 's/^siteName:.*/siteName: "nico-e2e"/' \
  -e 's/^  volumeSize: "10Gi"/  volumeSize: "2Gi"/' \
  -e '/^rest:/,/^[^ ]/ s/^  enabled: true/  enabled: false/' \
  -e '/^flow:/,/^[^ ]/ s/^  enabled: true/  enabled: false/' \
  /opt/nico/src/helm-prereqs/values.yaml
sed -i \
  '/operators\/values\/vault.yaml/a\      - /opt/nico/lab-values/vault.yaml' \
  /opt/nico/src/helm-prereqs/helmfile.yaml
# The pinned setup script probes nico_rest for 120 seconds even when both its
# value and release are disabled. Remove only that exact optional block for the
# Core-only lab; the following database-credential readiness gate is retained.
sed -i \
  '/^# Install pg_trgm on nico_rest/,/^echo "Waiting for DB credentials/ { /^echo "Waiting for DB credentials/!d; }' \
  /opt/nico/src/helm-prereqs/setup.sh
PATCH_PREREQUISITES

vm_cmd shell site-controller-1 -- sudo env \
  KUBECONFIG=/etc/rancher/k3s/k3s.yaml \
  NICO_IMAGE_REGISTRY="$NICO_IMAGE_REGISTRY" \
  NICO_CORE_IMAGE_TAG="$NICO_CORE_IMAGE_TAG" \
  NICO_MANAGE_DEFAULT_STORAGE_CLASS=false \
  bash /opt/nico/src/helm-prereqs/setup.sh \
  -y --skip-dpf --skip-rest --skip-flow \
  --core-values /opt/nico/lab-values/nico-core.yaml \
  --metallb-config /opt/nico/lab-values/metallb.yaml

VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/verify-nico.sh"
