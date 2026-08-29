#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
vm_binary=${VM_BIN:-$repo_root/build/bin/vm}
deps_dir=$repo_root/library/nico-deps
images_dir=$repo_root/library/nico-images
nico_dir=$repo_root/library/nico

[[ -x "$vm_binary" ]] || {
  printf 'repository-built vm is missing: %s\n' "$vm_binary" >&2
  exit 1
}

"$vm_binary" --state-dir "$repo_root/.state" stack validate \
  -f "$example_dir/control-plane.vm.yaml" >/dev/null
"$vm_binary" --state-dir "$repo_root/.state" stack validate \
  -f "$example_dir/vm.yaml" >/dev/null

for script in \
  guest-kubectl.sh \
  run.sh \
  test.sh \
  attach-nico.sh \
  seed-credentials.sh \
  get-token.sh \
  provision.sh \
  verify.sh \
  verify-agents.sh \
  verify-power-control.sh \
  verify-control-plane-restart.sh \
  down.sh \
  control-plane/provision.sh \
  control-plane/build-pxe-artifacts.sh \
  control-plane/provision-lab.sh \
  "$deps_dir/enable-addons.sh" \
  "$deps_dir/first-boot.sh" \
  "$deps_dir/provision.sh" \
  "$deps_dir/wait-registry.sh" \
  "$images_dir/build-arm64-nico.sh" \
  "$images_dir/build-dhcp-server.sh" \
  "$images_dir/build-dpu-agent.sh" \
  "$images_dir/provision.sh" \
  "$nico_dir/configure-runtime.sh" \
  "$nico_dir/first-boot.sh" \
  "$nico_dir/prepare-certificate-refresh.sh" \
  "$nico_dir/refresh-certificates.sh" \
  "$nico_dir/provision.sh" \
  "$nico_dir/unseal-vault.sh"; do
  case "$script" in
    /*) bash -n "$script" ;;
    *) bash -n "$example_dir/$script" ;;
  esac
done

for script in run.sh build-pxe-artifacts.sh; do
  [[ -x "$example_dir/$script" ]] || {
    printf 'NICo-local entrypoint is not executable: %s\n' "$example_dir/$script" >&2
    exit 1
  }
done

# The reusable library owns the complete build and deployment pipeline.
grep -Fq 'vm_from = "library/ubuntu-26.04-amd64"' "$deps_dir/Image.pkr.hcl"
grep -Fq 'vm_from = "library/nico-deps"' "$images_dir/Image.pkr.hcl"
grep -Fq 'vm_from = "library/nico-images"' "$nico_dir/Image.pkr.hcl"
grep -Fq 'vm_from = "library/nico"' "$example_dir/control-plane/Image.pkr.hcl"

grep -Fq 'snap install microk8s' "$deps_dir/first-boot.sh"
grep -Fq 'dns hostpath-storage helm3 community multus registry' \
  "$deps_dir/first-boot.sh"
grep -Fq '/usr/local/libexec/vm-nico-wait-registry' \
  "$deps_dir/first-boot.sh"
grep -Fq 'curl --connect-timeout 2 --max-time 5' \
  "$deps_dir/wait-registry.sh"
grep -Fq 'docker-buildx docker.io git golang-go' "$deps_dir/provision.sh"
grep -Fq 'helmfile_version=1.7.2' "$deps_dir/provision.sh"
grep -Fq 'sha256sum --check --strict' "$deps_dir/provision.sh"

grep -Fq 'git clone --depth 1 --branch "$NICO_BRANCH" --recurse-submodules' \
  "$images_dir/provision.sh"
grep -Fq 'make -C "$source_dir" images-core' "$images_dir/provision.sh"
grep -Fq 'make -C "$source_dir/rest-api" docker-build' "$images_dir/provision.sh"
grep -Fq 'REST_IMAGES="$image"' "$images_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-build-arm64 "$source_dir"' \
  "$images_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-bmc-mock/build.sh' "$images_dir/provision.sh"
grep -Fq 'docker pull --platform linux/amd64 quay.io/keycloak/keycloak:24.0' \
  "$images_dir/provision.sh"
grep -Fq '/usr/share/nico/forge-scout' "$images_dir/provision.sh"
grep -Fq '/usr/share/nico/source-revision' "$images_dir/provision.sh"
if grep -Fq 'helm-prereqs/setup.sh' "$images_dir/provision.sh"; then
  printf 'library/nico-images must build and retain images without deploying NICo\n' >&2
  exit 1
fi

grep -Fq '"$source_dir/helm-prereqs/setup.sh" -y --skip-dpf \' \
  "$nico_dir/provision.sh"
grep -Fq '/usr/local/libexec/vm-nico-wait-registry' \
  "$nico_dir/provision.sh"
grep -Fq -- '--metallb-config /tmp/nico-metallb-config </dev/null' \
  "$nico_dir/provision.sh"
grep -Fq -- '--core-values /tmp/nico-core-values.yaml' "$nico_dir/provision.sh"
grep -Fq 'systemctl enable vm-nico-vault-unseal.service' "$nico_dir/provision.sh"
grep -Fq '/usr/local/libexec/vm-nico-prepare-certificate-refresh' \
  "$nico_dir/provision.sh"
if rg -n 'git clone|images-core|REST_IMAGES=|docker buildx build' \
    "$nico_dir/provision.sh"; then
  printf 'library/nico must deploy the retained payload without rebuilding it\n' >&2
  exit 1
fi

# The example child may install lab fixtures, but cannot own NICo source,
# product-image builds, or stack deployment.
grep -Fq 'test -s /usr/share/nico/forge-scout' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'cp -a "$source_dir/pxe" /usr/share/nico-local/source/pxe' \
  "$example_dir/control-plane/provision.sh"
grep -Fq '/usr/local/libexec/vm-nico-prepare-certificate-refresh' \
  "$example_dir/control-plane/provision.sh"
if rg -n 'git clone|images-core|REST_IMAGES=|helm-prereqs/setup.sh|build-arm64-nico|bmc-mock/build.sh' \
    "$example_dir/control-plane"; then
  printf 'NICo-local control-plane child must not build or deploy NICo\n' >&2
  exit 1
fi
grep -Fq 'NICO_CONFIGURE_RUNTIME=false' \
  "$example_dir/control-plane/Image.pkr.hcl"

for assignment in \
  'NICO_ADMIN_MAC:' \
  'NICO_FABRIC_MAC:' \
  'NICO_ADMIN_ADDRESS:' \
  'NICO_NETWORK_MTU:'; do
  grep -Fq "$assignment" "$example_dir/control-plane.vm.yaml"
done
grep -Fq ': "${NICO_ADMIN_MAC:?NICO_ADMIN_MAC is required}"' \
  "$nico_dir/configure-runtime.sh"
grep -Fq ': "${NICO_FABRIC_MAC:?NICO_FABRIC_MAC is required}"' \
  "$nico_dir/configure-runtime.sh"
grep -Fq ': "${NICO_ADMIN_ADDRESS:?NICO_ADMIN_ADDRESS is required}"' \
  "$nico_dir/configure-runtime.sh"
grep -Fq 'mtu=${NICO_NETWORK_MTU:-1500}' "$nico_dir/configure-runtime.sh"

for layer in nico-deps nico-images nico; do
  grep -Fq 'disk_discard         = "unmap"' "$repo_root/library/$layer/Image.pkr.hcl"
  grep -Fq 'disk_detect_zeroes   = "unmap"' "$repo_root/library/$layer/Image.pkr.hcl"
  grep -Fq 'cpu_model            = "max"' "$repo_root/library/$layer/Image.pkr.hcl"
done

grep -Fq 'image: nico-local/control-plane' "$example_dir/control-plane.vm.yaml"
grep -Fq 'image: nico-local/dpu' "$example_dir/vm.yaml"
grep -Fq 'image: nico-local/bmc' "$example_dir/vm.yaml"
grep -Fq 'expected 13' "$example_dir/verify.sh"
grep -Fq '10.120.0.176/24' "$example_dir/attach-nico.sh"
grep -Fq 'sudo cat /usr/share/nico/forge-scout' "$example_dir/run.sh"
grep -Fq 'sudo /usr/share/nico-local/provision-lab.sh' "$example_dir/run.sh"
grep -Fq 'library/nico-deps' "$example_dir/run.sh"
grep -Fq 'library/nico-images' "$example_dir/run.sh"
grep -Fq 'library/nico' "$example_dir/run.sh"
grep -Fq '"$VM_BIN" setup' "$example_dir/run.sh"
grep -Fq '"$repo_root/library/bmc/build-inputs.sh"' "$example_dir/run.sh"
grep -Fq '"$repo_root/library/dpu/build-inputs.sh"' "$example_dir/run.sh"

grep -Fq '192.168.49.250:32000/nico/bmc-mock:nico-local' \
  "$example_dir/bmc/Image.pkr.hcl"
grep -Fq '192.168.49.250:32000/nico/forge-dpu-agent:nico-local' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'sudo /snap/bin/microk8s kubectl' "$example_dir/guest-kubectl.sh"
grep -Fq 'sudo /usr/local/libexec/nico-local-build-pxe-artifacts -' \
  "$example_dir/build-pxe-artifacts.sh"
grep -Fq 'docker buildx build --platform linux/amd64 --push' \
  "$example_dir/control-plane/build-pxe-artifacts.sh"
grep -Fq 'verify-power-control.sh" 1 dpu' "$example_dir/test.sh"
grep -Fq '/usr/share/nico-local/detach-nico.sh' "$example_dir/down.sh"
grep -Fq 'shell "$machine" -- \' "$example_dir/get-token.sh"

if grep -Eq '(^|[[:space:]])helm([[:space:]]|$)|/snap/microk8s/current/kubectl' \
    "$example_dir/run.sh"; then
  printf 'NICo-local orchestration must not invoke host Helm or kubectl\n' >&2
  exit 1
fi
if grep -Fq '/path/to/infra-controller' "$example_dir/run.sh"; then
  printf 'NICo-local orchestration must not accept host NICo source\n' >&2
  exit 1
fi
if grep -Fq 'docker ' "$example_dir/run.sh"; then
  printf 'NICo-local orchestration must not invoke host Docker\n' >&2
  exit 1
fi

grep -Fq 'vm-nico-refresh-certificates' "$nico_dir/first-boot.sh"
grep -Fq 'install -d -m 0755 /var/lib/vm' \
  "$nico_dir/prepare-certificate-refresh.sh"
grep -Fq 'vm-nico-vault-unseal.service' \
  "$example_dir/verify-control-plane-restart.sh"

values_test_dir=$(mktemp -d)
trap 'rm -rf -- "$values_test_dir"' EXIT
cat >"$values_test_dir/microk8s" <<'SCRIPT'
#!/bin/sh
set -eu
test "$1" = enable
count=0
test ! -f "$VM_NICO_ADDON_TEST_COUNT" || count=$(cat "$VM_NICO_ADDON_TEST_COUNT")
count=$((count + 1))
printf '%s\n' "$count" >"$VM_NICO_ADDON_TEST_COUNT"
test "$count" -gt 1
SCRIPT
chmod +x "$values_test_dir/microk8s"
VM_NICO_ADDON_RETRY_DELAY_SECONDS=0 \
VM_NICO_ADDON_TEST_COUNT="$values_test_dir/addon-attempts" \
  "$deps_dir/enable-addons.sh" "$values_test_dir/microk8s" multus
test "$(cat "$values_test_dir/addon-attempts")" = 2

cat >"$values_test_dir/curl" <<'SCRIPT'
#!/bin/sh
set -eu
count=0
test ! -f "$VM_NICO_REGISTRY_TEST_COUNT" || count=$(cat "$VM_NICO_REGISTRY_TEST_COUNT")
count=$((count + 1))
printf '%s\n' "$count" >"$VM_NICO_REGISTRY_TEST_COUNT"
test "$count" -gt 1
SCRIPT
chmod +x "$values_test_dir/curl"
PATH="$values_test_dir:$PATH" \
VM_NICO_REGISTRY_WAIT_ATTEMPTS=2 \
VM_NICO_REGISTRY_RETRY_DELAY_SECONDS=0 \
VM_NICO_REGISTRY_TEST_COUNT="$values_test_dir/registry-attempts" \
  "$deps_dir/wait-registry.sh"
test "$(cat "$values_test_dir/registry-attempts")" = 2

python3 "$nico_dir/prepare-core-values.py" \
  "$test_dir/testdata/nico-core-blank.yaml" \
  "$values_test_dir/nico-core.yaml" \
  registry.example.test/nico \
  test-tag
for expected in \
  'imagePullSecrets: []' \
  'hostname: "nico-api.nico-local.test"' \
  'sitename = "nico-local-dns-lab"' \
  'allow_insecure_discovery = true' \
  'prefix = "192.168.49.0/24"' \
  'prefix = "192.168.50.0/24"' \
  'metallb.universe.tf/loadBalancerIPs: "192.168.49.221"' \
  'metallb.universe.tf/loadBalancerIPs: "192.168.49.200"' \
  'nameservers: "192.168.49.206"' \
  'repository: "registry.example.test/nico/nico-unbound"' \
  'tag: "test-tag"' \
  'addresses: ["192.168.49.203", "192.168.49.204", "192.168.49.205"]'; do
  grep -Fq "$expected" "$values_test_dir/nico-core.yaml"
done

cp "$test_dir/testdata/keycloak-production.yaml" "$values_test_dir/keycloak.yaml"
cp "$test_dir/testdata/keycloak-setup-production.sh" "$values_test_dir/keycloak-setup.sh"
python3 "$nico_dir/prepare-keycloak.py" \
  "$values_test_dir/keycloak.yaml" "$values_test_dir/keycloak-setup.sh"
grep -Fq 'image: localhost:32000/nico/keycloak:24.0' \
  "$values_test_dir/keycloak.yaml"
if grep -Fq 'imagePullSecrets:' "$values_test_dir/keycloak.yaml"; then
  printf 'NICo Keycloak must not require an image pull secret\n' >&2
  exit 1
fi

cp "$test_dir/testdata/vault-production.yaml" "$values_test_dir/vault.yaml"
cp "$test_dir/testdata/prereqs-production.yaml" "$values_test_dir/prereqs.yaml"
cp "$test_dir/testdata/unseal-production.sh" "$values_test_dir/unseal-vault.sh"
cp "$test_dir/testdata/preflight-production.sh" "$values_test_dir/preflight.sh"
python3 "$nico_dir/prepare-prereqs-values.py" \
  "$values_test_dir/vault.yaml" "$values_test_dir/prereqs.yaml" \
  "$values_test_dir/unseal-vault.sh" "$values_test_dir/preflight.sh"
grep -Fq 'replicas: 1' "$values_test_dir/vault.yaml"
grep -Fq 'min_quorum                    = 1' "$values_test_dir/vault.yaml"
grep -Fq 'instances: 1' "$values_test_dir/prereqs.yaml"
grep -Fq 'synchronousMode: false' "$values_test_dir/prereqs.yaml"
grep -Fq 'for POD in vault-0; do' "$values_test_dir/unseal-vault.sh"
grep -Fq '"${_schedulable}" -lt 1' "$values_test_dir/preflight.sh"

printf 'NICo library layering and NICo-local composition are valid.\n'
