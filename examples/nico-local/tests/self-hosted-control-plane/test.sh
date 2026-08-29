#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
vm_binary=${VM_BIN:-$repo_root/build/bin/vm}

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
  control-plane/first-boot.sh \
  control-plane/prepare-runtime.sh \
  control-plane/unseal-vault.sh \
  control-plane/build-pxe-artifacts.sh \
  control-plane/provision-lab.sh; do
  bash -n "$example_dir/$script"
done

for script in run.sh build-pxe-artifacts.sh; do
  [[ -x "$example_dir/$script" ]] || {
    printf 'NICo-local entrypoint is not executable: %s\n' "$example_dir/$script" >&2
    exit 1
  }
done

grep -Fq 'image: nico-local/control-plane' "$example_dir/control-plane.vm.yaml"
grep -Fq 'image: nico-local/dpu' "$example_dir/vm.yaml"
grep -Fq 'image: nico-local/bmc' "$example_dir/vm.yaml"
grep -Fq 'expected 13' "$example_dir/verify.sh"
grep -Fq '10.120.0.176/24' "$example_dir/attach-nico.sh"
if sed -n '/^  nico-local-dpu-1:/,/^  nico-local-host-bmc-1:/p' \
    "$example_dir/vm.yaml" | grep -A1 'DPU_FABRIC_PEER_IPS:' |
    grep -Fq 'value: 10.120.0.21'; then
  printf 'NICo-local DPU must not list its own fabric address as a peer\n' >&2
  exit 1
fi
grep -Fq 'git clone --depth 1 --branch "$NICO_BRANCH" --recurse-submodules' \
  "$example_dir/control-plane/provision.sh"
grep -Fq '"$source_dir/helm-prereqs/setup.sh" -y --skip-dpf \' \
  "$example_dir/control-plane/provision.sh"
grep -Fq -- '--metallb-config /tmp/nico-local-metallb-config </dev/null' \
  "$example_dir/control-plane/provision.sh"
grep -Fq -- '--core-values /tmp/nico-local-core-values.yaml' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'source      = "metallb-config.yaml"' \
  "$example_dir/control-plane/Image.pkr.hcl"
grep -Fq 'destination = "/tmp/nico-local-metallb-config"' \
  "$example_dir/control-plane/Image.pkr.hcl"
grep -Fq '192.168.49.200-192.168.49.220' \
  "$example_dir/control-plane/metallb-config.yaml"
grep -Fq '192.168.49.221-192.168.49.230' \
  "$example_dir/control-plane/metallb-config.yaml"
grep -Fq 'kind: L2Advertisement' \
  "$example_dir/control-plane/metallb-config.yaml"
grep -Fq -- '- vip-pool-internal' \
  "$example_dir/control-plane/metallb-config.yaml"
grep -Fq -- '- vip-pool-external' \
  "$example_dir/control-plane/metallb-config.yaml"
grep -Fq 'make -C "$source_dir" images-core' \
  "$example_dir/control-plane/provision.sh"
grep -Fq -- '--tag "$registry/nvmetal-carbide:$NICO_IMAGE_TAG"' \
  "$example_dir/control-plane/provision.sh"
grep -Fq '"$registry/nico:$NICO_IMAGE_TAG"' \
  "$example_dir/control-plane/provision.sh"
if grep -Fq 'CREATE_CORE_ALIAS' "$example_dir/control-plane/provision.sh"; then
  printf 'NICo-local must publish the deployed Core alias instead of passing an unsupported upstream variable\n' >&2
  exit 1
fi
grep -Fq 'helmfile_version=1.7.2' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'helmfile_sha256=7f09def5bfc6ebd33cbfded74c19f4e58757b0f44887902663d5dc67ac640ff5' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'sha256sum --check --strict' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'make -C "$source_dir/rest-api" docker-build' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'REST_IMAGES="$image"' "$example_dir/control-plane/provision.sh"
grep -Fq 'for attempt in {1..3}; do' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'warning: REST image $image build attempt $attempt failed; retrying' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'failed to build REST image $image after 3 attempts' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'NICO_ARCHES=amd64' "$example_dir/control-plane/provision.sh"
if grep -Fq 'IMAGE_ARCHES=' "$example_dir/control-plane/provision.sh"; then
  printf 'NICo architecture selection must use the upstream NICO_ARCHES variable\n' >&2
  exit 1
fi
grep -Fq 'snap restart microk8s' "$example_dir/control-plane/provision.sh"
grep -Fq '/usr/local/libexec/vm-first-boot' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'disk_discard         = "unmap"' \
  "$example_dir/control-plane/Image.pkr.hcl"
grep -Fq 'disk_detect_zeroes   = "unmap"' \
  "$example_dir/control-plane/Image.pkr.hcl"
grep -Fq 'cpu_model            = "max"' \
  "$example_dir/control-plane/Image.pkr.hcl"
if grep -Fq 'cpu_model            = "host"' \
    "$example_dir/control-plane/Image.pkr.hcl"; then
  printf 'NICo-local control-plane image builds must remain portable without KVM\n' >&2
  exit 1
fi
grep -Fq 'docker system prune --all --force --volumes' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'openssh-client patch' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'source      = "../../../library/bmc/bmc-mock/build.sh"' \
  "$example_dir/control-plane/Image.pkr.hcl"
grep -Fq 'source      = "../../../library/bmc/bmc-mock/source.env"' \
  "$example_dir/control-plane/Image.pkr.hcl"
grep -Fq 'source      = "../../../library/bmc/bmc-mock/configurable-dpu-firmware.patch"' \
  "$example_dir/control-plane/Image.pkr.hcl"
grep -Fq '/usr/local/libexec/nico-local-bmc-mock/build.sh \' \
  "$example_dir/control-plane/provision.sh"
grep -Fq '"$registry/bmc-mock:nico-local"' \
  "$example_dir/control-plane/provision.sh"
if grep -Fq 'nico-local-build-bmc-mock "$source_dir"' \
    "$example_dir/control-plane/provision.sh"; then
  printf 'NICo-local must invoke the pinned guest BMC builder with an image reference\n' >&2
  exit 1
fi
grep -Fq 'fstrim --all --verbose' \
  "$example_dir/control-plane/provision.sh"
[[ $(grep -Fc 'reclaim_build_space' \
  "$example_dir/control-plane/provision.sh") -eq 4 ]] || {
  printf 'NICo control-plane build must reclaim space after Core, each REST image, and final cleanup\n' >&2
  exit 1
}
grep -Fq 'test -d /var/lib/vm/nico-last-cert-refresh' \
  "$example_dir/control-plane/Image.pkr.hcl"
grep -Fq 'attempts = 100, interval = "20s"' \
  "$example_dir/control-plane/Image.pkr.hcl"
if grep -Fq '/run/vm-nico-local-control-plane-ready' \
    "$example_dir/control-plane/Image.pkr.hcl"; then
  printf 'NICo-local readiness must survive an ordinary VM restart\n' >&2
  exit 1
fi
grep -Fq 'kubernetes_node=nico-control-plane' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'local-hostname: nico-control-plane' \
  "$example_dir/control-plane/Image.pkr.hcl"
grep -Fq 'vm-nico-refresh-certificates' "$repo_root/library/nico/first-boot.sh"
grep -Fq 'install -d -m 0755 /var/lib/vm' \
  "$repo_root/library/nico/prepare-certificate-refresh.sh"
grep -Fq '192.168.49.250:32000/nico/bmc-mock:nico-local' \
  "$example_dir/bmc/Image.pkr.hcl"
grep -Fq '192.168.49.250:32000/nico/forge-dpu-agent:nico-local' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'sudo /snap/bin/microk8s kubectl' "$example_dir/guest-kubectl.sh"
grep -Fq 'sudo cat /usr/share/nico-local/forge-scout' "$example_dir/run.sh"
grep -Fq 'sudo /usr/share/nico-local/provision-lab.sh' "$example_dir/run.sh"
grep -Fq '"$VM_BIN" setup' "$example_dir/run.sh"
grep -Fq '"$repo_root/library/bmc/build-inputs.sh"' "$example_dir/run.sh"
grep -Fq '"$repo_root/library/dpu/build-inputs.sh"' "$example_dir/run.sh"
grep -Fq 'verify-power-control.sh" 1 dpu' "$example_dir/test.sh"
grep -Fq '/usr/share/nico-local/detach-nico.sh' "$example_dir/down.sh"
grep -Fq 'sudo /usr/local/libexec/nico-local-build-pxe-artifacts -' \
  "$example_dir/build-pxe-artifacts.sh"
grep -Fq 'docker buildx build --platform linux/amd64 --push' \
  "$example_dir/control-plane/build-pxe-artifacts.sh"
grep -Fq 'cp -a "$source_dir/pxe" /usr/share/nico-local/source/pxe' \
  "$example_dir/control-plane/provision.sh"
if grep -Fq 'build: node' "$example_dir/vm.yaml"; then
  printf 'NICo-local must not require an externally supplied host lifecycle adapter\n' >&2
  exit 1
fi
grep -Fq 'shell "$machine" -- \' "$example_dir/get-token.sh"
if grep -Fq 'curlimages/curl' "$example_dir/get-token.sh"; then
  printf 'NICo-local token acquisition must not pull a runtime utility image\n' >&2
  exit 1
fi

grep -Fq 'KUBECTL_BIN="$example_dir/guest-kubectl.sh"' "$example_dir/run.sh"
if grep -Eq '(^|[[:space:]])helm([[:space:]]|$)|/snap/microk8s/current/kubectl' \
    "$example_dir/run.sh"; then
  printf 'NICo-local orchestration must not invoke host Helm or kubectl\n' >&2
  exit 1
fi
if grep -Fq '/path/to/infra-controller' "$example_dir/run.sh"; then
  printf 'NICo-local orchestration must not accept host NICo source\n' >&2
  exit 1
fi
if grep -q 'infra-controller-dante-lab' \
    "$example_dir/dpu/Image.pkr.hcl" "$example_dir/run.sh"; then
  printf 'NICo-local assets must not fall back to an external Dante checkout\n' >&2
  exit 1
fi
if grep -Fq 'docker ' "$example_dir/run.sh"; then
  printf 'NICo-local orchestration must not invoke host Docker\n' >&2
  exit 1
fi
if grep -Eq '^openssl([[:space:]]|$)' "$example_dir/run.sh"; then
  printf 'NICo-local orchestration must not invoke host OpenSSL\n' >&2
  exit 1
fi
if grep -Fq 'systemctl --user' "$example_dir/verify.sh"; then
  printf 'NICo-local verification must not require a systemd-managed host daemon\n' >&2
  exit 1
fi

values_test_dir=$(mktemp -d)
trap 'rm -rf -- "$values_test_dir"' EXIT
python3 "$example_dir/control-plane/prepare-core-values.py" \
  "$test_dir/testdata/nico-core-blank.yaml" \
  "$values_test_dir/nico-core.yaml"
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
  'repository: "localhost:32000/nico/nico-local-unbound"' \
  'addresses: ["192.168.49.203", "192.168.49.204", "192.168.49.205"]'; do
  grep -Fq "$expected" "$values_test_dir/nico-core.yaml"
done
if grep -Fq -- '- name: imagepullsecret' "$values_test_dir/nico-core.yaml"; then
  printf 'NICo-local must not reference a pull secret for its unauthenticated guest registry\n' >&2
  exit 1
fi
[[ $(grep -Fc 'legacyAlias:' "$values_test_dir/nico-core.yaml") -eq 2 ]] || {
  printf 'NICo-local generated values must configure both legacy aliases\n' >&2
  exit 1
}
for section in nico-api nico-pxe; do
  sed -n "/^$section:/,/^[^ ]/p" "$values_test_dir/nico-core.yaml" |
    grep -A1 '^  legacyAlias:$' | grep -Fxq '    enabled: false' || {
      printf 'NICo-local generated values must disable %s legacy aliases\n' "$section" >&2
      exit 1
    }
done
if grep -Fq 'loadBalancerIPs: ""' "$values_test_dir/nico-core.yaml"; then
  printf 'NICo-local generated values must populate every service VIP\n' >&2
  exit 1
fi
grep -Fq -- '--tag "$registry/nico-local-unbound:nico-local"' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'source      = "unbound.Dockerfile"' \
  "$example_dir/control-plane/Image.pkr.hcl"
grep -Fq 'docker pull --platform linux/amd64 quay.io/keycloak/keycloak:24.0' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'docker push "$registry/keycloak:24.0"' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'source      = "prepare-keycloak.py"' \
  "$example_dir/control-plane/Image.pkr.hcl"

cp "$test_dir/testdata/keycloak-production.yaml" \
  "$values_test_dir/keycloak.yaml"
cp "$test_dir/testdata/keycloak-setup-production.sh" \
  "$values_test_dir/keycloak-setup.sh"
python3 "$example_dir/control-plane/prepare-keycloak.py" \
  "$values_test_dir/keycloak.yaml" "$values_test_dir/keycloak-setup.sh"
grep -Fq 'image: localhost:32000/nico/keycloak:24.0' \
  "$values_test_dir/keycloak.yaml"
if grep -Fq 'imagePullSecrets:' "$values_test_dir/keycloak.yaml"; then
  printf 'NICo-local Keycloak must not require an image pull secret\n' >&2
  exit 1
fi
grep -Fq -- '--timeout=10m' "$values_test_dir/keycloak-setup.sh"
grep -Fq 'kubectl describe pods' "$values_test_dir/keycloak-setup.sh"
grep -Fq 'kubectl logs' "$values_test_dir/keycloak-setup.sh"
cp "$test_dir/testdata/keycloak-production-no-secret.yaml" \
  "$values_test_dir/keycloak-no-secret.yaml"
cp "$test_dir/testdata/keycloak-setup-production.sh" \
  "$values_test_dir/keycloak-setup-no-secret.sh"
python3 "$example_dir/control-plane/prepare-keycloak.py" \
  "$values_test_dir/keycloak-no-secret.yaml" \
  "$values_test_dir/keycloak-setup-no-secret.sh"
grep -Fq 'image: localhost:32000/nico/keycloak:24.0' \
  "$values_test_dir/keycloak-no-secret.yaml"
if grep -Fq 'imagePullSecrets:' "$values_test_dir/keycloak-no-secret.yaml"; then
  printf 'NICo-local current Keycloak input must remain pull-secret-free\n' >&2
  exit 1
fi

cp "$test_dir/testdata/vault-production.yaml" "$values_test_dir/vault.yaml"
cp "$test_dir/testdata/prereqs-production.yaml" "$values_test_dir/prereqs.yaml"
cp "$test_dir/testdata/unseal-production.sh" "$values_test_dir/unseal-vault.sh"
cp "$test_dir/testdata/preflight-production.sh" "$values_test_dir/preflight.sh"
python3 "$example_dir/control-plane/prepare-prereqs-values.py" \
  "$values_test_dir/vault.yaml" "$values_test_dir/prereqs.yaml" \
  "$values_test_dir/unseal-vault.sh" "$values_test_dir/preflight.sh"
grep -Fq 'replicas: 1' "$values_test_dir/vault.yaml"
grep -Fq 'memory: 256Mi' "$values_test_dir/vault.yaml"
grep -Fq 'min_quorum                    = 1' "$values_test_dir/vault.yaml"
grep -Fq 'instances: 1' "$values_test_dir/prereqs.yaml"
grep -Fq 'synchronousMode: false' "$values_test_dir/prereqs.yaml"
grep -Fq 'memory: "512Mi"' "$values_test_dir/prereqs.yaml"
grep -Fq 'siteName: "nico-local-dns-lab"' "$values_test_dir/prereqs.yaml"
grep -Fq 'for POD in vault-0; do' "$values_test_dir/unseal-vault.sh"
grep -Fq '"https://${VAULT_POD_IP}:8200/v1/sys/init"' \
  "$values_test_dir/unseal-vault.sh"
grep -Fq "jsonpath='{.status.podIP}'" "$values_test_dir/unseal-vault.sh"
if grep -Fq 'VAULT_SERVICE_IP' "$values_test_dir/unseal-vault.sh"; then
  printf 'Vault initialization cannot use a Service without ready endpoints\n' >&2
  exit 1
fi
grep -Fq -- '--data '\''{"secret_shares":5,"secret_threshold":3}'\''' \
  "$values_test_dir/unseal-vault.sh"
grep -Fq 'unseal_keys_b64: .keys_base64' \
  "$values_test_dir/unseal-vault.sh"
if grep -Fq 'vault operator init' "$values_test_dir/unseal-vault.sh"; then
  printf 'NICo-local build-time Vault initialization must not depend on kubectl exec\n' >&2
  exit 1
fi
if grep -Eq 'unseal_pod vault-[12]' "$values_test_dir/unseal-vault.sh"; then
  printf 'NICo-local build-time unseal must target only its single Vault pod\n' >&2
  exit 1
fi
grep -Fq '"${_schedulable}" -lt 1' "$values_test_dir/preflight.sh"
grep -Fq 'at least 1 required for the NICo-local single-instance deployment' \
  "$values_test_dir/preflight.sh"
if grep -Fq 'at least 3 required for HA Vault and Postgres' \
    "$values_test_dir/preflight.sh"; then
  printf 'NICo-local preflight must not require the upstream HA node count\n' >&2
  exit 1
fi
grep -Fq 'source      = "prepare-prereqs-values.py"' \
  "$example_dir/control-plane/Image.pkr.hcl"
grep -Fq 'systemctl enable vm-nico-local-vault-unseal.service' \
  "$example_dir/control-plane/provision.sh"
grep -Fq 'vm-nico-local-vault-unseal.service' \
  "$example_dir/verify-control-plane-restart.sh"

printf 'NICo-local self-building control-plane composition is valid.\n'
