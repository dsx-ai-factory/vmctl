#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
lab_dir=$repo_root/library/nico/lab

work_dir=$(mktemp -d)
cleanup() {
  rm -rf -- "$work_dir"
}
trap cleanup EXIT HUP INT TERM

# The media entrypoint delegates to the selected installer and preserves its
# result, regardless of unrelated tools available in the environment.
mkdir -p "$work_dir/bin"
printf '#!/bin/sh\nprintf "installer called\\n"\nexit 17\n' >"$work_dir/installer"
printf '#!/bin/sh\nexit 99\n' >"$work_dir/bin/qemu-img"
chmod +x "$work_dir/installer" "$work_dir/bin/qemu-img"
sed "s|^firmware_installer=.*|firmware_installer=$work_dir/installer|" \
  "$lab_dir/boot-artifacts/disk-imaging.sh" >"$work_dir/entrypoint"
if output=$(PATH="$work_dir/bin:$PATH" bash "$work_dir/entrypoint" 2>&1); then
  echo 'Installer failure was not propagated' >&2
  exit 1
else
  test "$?" -eq 17
fi
test "$output" = 'installer called'

publisher_digest=$(printf '%064d' 0 | tr 0 c)
mkdir -p "$work_dir/publisher/source/layers/$publisher_digest"
mkdir -p "$work_dir/publisher/bin"
printf '{"topHash":"sha256:%s"}\n' "$publisher_digest" \
  >"$work_dir/publisher/source/manifest.json"
printf 'test-qcow2-content' \
  >"$work_dir/publisher/source/layers/$publisher_digest/disk.qcow2"
tar -czf "$work_dir/publisher/dpu.vmi" -C "$work_dir/publisher/source" .

# Build the real Go BFB packer; only the image-builder conversion is stubbed.
go build -buildvcs=false -o "$work_dir/publisher/installer-media" "$example_dir/src/installer-media"
cat >"$work_dir/publisher/bin/docker" <<'FAKE_CONVERTER'
#!/usr/bin/env bash
set -euo pipefail
if [[ ${FAIL_CONVERSION:-false} == true ]]; then
  echo 'simulated disk conversion failure' >&2
  exit 23
fi
[[ $1 == run && $2 == --rm && $3 == --network && $4 == none ]]
shift 4
[[ $1 == --volume && $3 == --volume ]]
source_dir=${2%:/image:ro}
build_work=${4%:/work}
shift 4
[[ $1 == --entrypoint && $2 == qemu-img && $3 == nico-local-pxe-builder:nico-local ]]
shift 3
[[ $# == 7 && $1 == convert && $2 == -f && $3 == qcow2 && $4 == -O && $5 == raw ]]
[[ $(head -c 18 "$source_dir/${6#/image/}") == test-qcow2-content ]]
printf 'conversion-at-build-time\n' >"$PUBLISHER_STATE/conversion"
printf 'test-raw-disk' >"$build_work/${7#/work/}"
truncate -s 4096 "$build_work/${7#/work/}"
cp "$build_work/${7#/work/}" "$PUBLISHER_STATE/expected.raw"
FAKE_CONVERTER
chmod +x "$work_dir/publisher/bin/docker"

cat >"$work_dir/publisher/oci-append" <<'FAKE_PUBLISHER'
#!/usr/bin/env bash
set -euo pipefail
while [[ "$#" -gt 0 ]]; do
  case "$1" in
    --base-image|--target-image|--label) shift 2 ;;
    --layer-dir) layer_dir=$2; shift 2 ;;
    *) echo "unexpected publisher argument: $1" >&2; exit 2 ;;
  esac
done
image_dir=$layer_dir/dpu-image/layers/$PUBLISHER_DIGEST
if [[ -f $image_dir/disk.bfb ]]; then
  test ! -e "$image_dir/disk.qcow2"
  cp "$image_dir/disk.bfb" "$PUBLISHER_STATE/published.bfb"
else
  cp "$image_dir/disk.qcow2" "$PUBLISHER_STATE/published.qcow2"
fi
FAKE_PUBLISHER
chmod +x "$work_dir/publisher/oci-append"

# A failed conversion must stop before packaging, metadata, or publication.
mkdir -p "$work_dir/publisher/failed"
if output=$(FAIL_CONVERSION=true NICO_LOCAL_DPU_IMAGE_AS_BFB=true \
  PATH="$work_dir/publisher/bin:$PATH" \
  NICO_LOCAL_INSTALLER_MEDIA=$work_dir/publisher/installer-media \
  NICO_LOCAL_INSTALL_IMAGE_METADATA_ROOT=$work_dir/publisher/failed/metadata \
  NICO_LOCAL_OCI_APPEND=$work_dir/publisher/oci-append \
  PUBLISHER_DIGEST=$publisher_digest \
  PUBLISHER_STATE=$work_dir/publisher/failed \
    "$lab_dir/publish-dpu-image.sh" "$work_dir/publisher/dpu.vmi" 2>&1); then
  echo 'BFB publication continued after disk conversion failed' >&2
  exit 1
else
  test "$?" -eq 23
fi
test "$output" = 'simulated disk conversion failure'
test ! -e "$work_dir/publisher/failed/metadata"
test ! -e "$work_dir/publisher/failed/published.bfb"

NICO_LOCAL_DPU_IMAGE_AS_BFB=true \
PATH="$work_dir/publisher/bin:$PATH" \
NICO_LOCAL_INSTALLER_MEDIA=$work_dir/publisher/installer-media \
NICO_LOCAL_INSTALL_IMAGE_METADATA_ROOT=$work_dir/publisher/metadata \
NICO_LOCAL_OCI_APPEND=$work_dir/publisher/oci-append \
PUBLISHER_DIGEST=$publisher_digest \
PUBLISHER_STATE=$work_dir/publisher \
  "$lab_dir/publish-dpu-image.sh" "$work_dir/publisher/dpu.vmi" >/dev/null

test "$(cat "$work_dir/publisher/conversion")" = conversion-at-build-time
# The Go installermedia suite owns LZ4 round-trip and corruption checks.
tar -xOf "$work_dir/publisher/published.bfb" disk.tar.lz4 >"$work_dir/publisher/disk.tar.lz4"
test "$(stat -c %s "$work_dir/publisher/disk.tar.lz4")" -lt 1024
raw_digest=$(sha256sum "$work_dir/publisher/expected.raw" | awk '{print $1}')
tar -xOf "$work_dir/publisher/published.bfb" manifest.json |
  jq -e --arg sha "$raw_digest" '.version == 3 and .size == 4096 and .sha256 == $sha' >/dev/null
test "$(sha256sum "$work_dir/publisher/published.bfb" | awk '{print $1}')" = \
  "$(cat "$work_dir/publisher/metadata/dpu/layer-sha256")"
strings "$work_dir/publisher/published.bfb" |
  awk '
    /This JSON represents/ { print "{"; found = 1 }
    found { print }
    /"Members@odata.count":/ { print "}"; exit }
  ' >"$work_dir/publisher/inventory.json"
jq -e '
  .["Members@odata.count"] == 4 and
  ([.Members[].Name] | sort) == (["BF3_ATF", "BF3_BSP", "BF3_UEFI", "DOCA"] | sort) and
  (.Members[] | select(.Name == "DOCA") | .Version) == "3.4.1000"
' "$work_dir/publisher/inventory.json" >/dev/null

# The shared PXE-only publisher contract remains byte-for-byte and does not
# require privileged image metadata paths when BFB wrapping is not selected.
mkdir -p "$work_dir/publisher/default"
NICO_LOCAL_OCI_APPEND=$work_dir/publisher/oci-append \
PUBLISHER_DIGEST=$publisher_digest \
PUBLISHER_STATE=$work_dir/publisher/default \
  "$lab_dir/publish-dpu-image.sh" "$work_dir/publisher/dpu.vmi" >/dev/null
test "$(sha256sum "$work_dir/publisher/default/published.qcow2" | awk '{print $1}')" = \
  "$(sha256sum "$work_dir/publisher/source/layers/$publisher_digest/disk.qcow2" | awk '{print $1}')"
if strings "$work_dir/publisher/default/published.qcow2" |
    grep -Fq 'This JSON represents'; then
  echo 'PXE-only DPU artifact unexpectedly received DPF BFB inventory' >&2
  exit 1
fi

mkdir -p "$work_dir/metadata"
printf 'sha256:%064d\n' 0 >"$work_dir/metadata/top-hash"
printf '%064d\n' 1 >"$work_dir/metadata/layer-sha256"
printf 'dpf\n' >"$work_dir/mode"
jq -n '{
  apiVersion:"v1", kind:"ConfigMap",
  metadata:{name:"nico-api-site-config-files", namespace:"nico-system"},
  data:{
    "nico-api-site-config.toml":"[dpf]\nenabled = true\n\n[dpf.deployments.bf3]\nbfb_url = \"https://content.mellanox.com/upstream.bfb\"\nflavor_name = \"preserved-flavor\"\ndeployment_name = \"preserved-deployment\"\nnode_label_key = \"preserved.example/node\"\n\n[dpf.dpu_agent_bootstrap_ca]\nsource = \"mounted\"\n",
    "compatibility-site-config.toml":"[dpf]\nenabled = true\n\n# [dpf.deployments.bf3]\n# bfb_url = \"https://content.mellanox.com/upstream.bfb\"\n# flavor_name = \"carbide-dpu-flavor\"\n# deployment_name = \"nico-deployment-v2\"\n# node_label_key = \"carbide.nvidia.com/controlled.node.v2\"\n\n[dpf.dpu_agent_bootstrap_ca]\nsource = \"mounted\"\n",
    "partial-site-config.toml":"[dpf]\nenabled = true\n\n[dpf.deployments.bf3]\nbfb_url = \"https://content.mellanox.com/upstream.bfb\"\nflavor_name = \"partial-preserved-flavor\"\n\n[dpf.dpu_agent_bootstrap_ca]\nsource = \"mounted\"\n"
  }
}' >"$work_dir/configmap.json"

cat >"$work_dir/kubectl" <<'FAKE_KUBECTL'
#!/usr/bin/env bash
set -euo pipefail
shift 2
case "$1" in
  get)
    cat "$FAKE_CONFIGMAP"
    ;;
  apply)
    cat >"$FAKE_CONFIGMAP.next"
    mv "$FAKE_CONFIGMAP.next" "$FAKE_CONFIGMAP"
    ;;
  *)
    echo "unexpected fake kubectl operation: $*" >&2
    exit 2
    ;;
esac
FAKE_KUBECTL
chmod +x "$work_dir/kubectl"

export FAKE_CONFIGMAP=$work_dir/configmap.json
NICO_LOCAL_PROVISIONING_MODE_FILE=$work_dir/mode \
NICO_LOCAL_DPU_IMAGE_METADATA_DIR=$work_dir/metadata \
NICO_LOCAL_KUBECTL_BIN=$work_dir/kubectl \
NICO_LOCAL_KUBECONFIG=$work_dir/kubeconfig \
  "$lab_dir/configure-dpf-bfb.sh" >/dev/null

expected_url="http://nico-pxe-external.nico-system.svc.cluster.local:8080/public/blobs/internal/dpu-image/layers/$(printf '%064d' 0)/disk.bfb"
jq -e --arg url "$expected_url" '
  all(.data[];
    contains("[dpf.deployments.bf3]\nbfb_url = \"" + $url + "\"")
  ) and
  (.data["nico-api-site-config.toml"] | contains("flavor_name = \"preserved-flavor\"")) and
  (.data["nico-api-site-config.toml"] | contains("deployment_name = \"preserved-deployment\"")) and
  (.data["nico-api-site-config.toml"] | contains("node_label_key = \"preserved.example/node\"")) and
  (.data["compatibility-site-config.toml"] | contains("flavor_name = \"carbide-dpu-flavor\"")) and
  (.data["compatibility-site-config.toml"] | contains("deployment_name = \"nico-deployment-v2\"")) and
  (.data["compatibility-site-config.toml"] | contains("node_label_key = \"carbide.nvidia.com/controlled.node.v2\"")) and
  (.data["partial-site-config.toml"] | contains("flavor_name = \"partial-preserved-flavor\"")) and
  (.data["partial-site-config.toml"] | contains("deployment_name = \"nico-deployment-v2\"")) and
  (.data["partial-site-config.toml"] | contains("node_label_key = \"carbide.nvidia.com/controlled.node.v2\"")) and
  (.data["nico-api-site-config.toml"] | contains("https://content.mellanox.com/upstream.bfb") | not) and
  (.data["partial-site-config.toml"] | contains("https://content.mellanox.com/upstream.bfb") | not)
' "$work_dir/configmap.json" >/dev/null

# The E2E verifier must accept the publisher's actual BFB selection, not the
# retired QCOW URL. Exercise its shell check against the configured site TOML.
bfb_check=$(sed -n '/^printf .*grep -Eq.*bfb_url/,/^}/p' "$example_dir/verify.sh")
test -n "$bfb_check"
site_config=$(jq -r '.data["nico-api-site-config.toml"]' "$work_dir/configmap.json")
site_config="$site_config" bash -ec "$bfb_check"
if site_config="${site_config//disk.bfb/disk.qcow2}" bash -ec "$bfb_check" >/dev/null 2>&1; then
  echo 'E2E verification accepted the retired QCOW BFB URL' >&2
  exit 1
fi

# Reapplying the same immutable selection is idempotent.
NICO_LOCAL_PROVISIONING_MODE_FILE=$work_dir/mode \
NICO_LOCAL_DPU_IMAGE_METADATA_DIR=$work_dir/metadata \
NICO_LOCAL_KUBECTL_BIN=$work_dir/kubectl \
NICO_LOCAL_KUBECONFIG=$work_dir/kubeconfig \
  "$lab_dir/configure-dpf-bfb.sh" >/dev/null

grep -Fq 'exec "$firmware_installer"' "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'nico-local-dpf-firmware-installer' "$lab_dir/build-pxe-artifacts.sh"
# The same binary must survive the installer reboot in read-only status mode.
grep -Fq 'source      = var.nico_local_firmware_installer_binary' "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'sudo install -m 0755 /tmp/nico-local-firmware-installer /usr/local/libexec/nico-local-firmware-installer' "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'sudo systemctl enable nico-local-firmware-status.service' "$example_dir/dpu/Image.pkr.hcl"
grep -Fxq 'ExecStart=/usr/local/libexec/nico-local-firmware-installer status' "$example_dir/dpu/nico-local-firmware-status.service"
grep -Fxq 'RequiresMountsFor=/boot/efi' "$example_dir/dpu/nico-local-firmware-status.service"
grep -Fxq 'ProtectSystem=strict' "$example_dir/dpu/nico-local-firmware-status.service"
if rg -n 'nico-local-disk-imaging.service|cloud-final.service.wants' \
    "$lab_dir/build-pxe-artifacts.sh" "$lab_dir/provision.sh"; then
  echo 'lab PXE build must use NICo qcow-imager disk-imaging.service exactly once' >&2
  exit 1
fi
test ! -e "$lab_dir/boot-artifacts/nico-local-disk-imaging.service"
grep -Fq -- '--extra-tree=/work/qcow-dpu-extra' "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'NICO_LOCAL_DPU_IMAGE_AS_BFB=true' "$lab_dir/finalize.sh"
publish_line=$(grep -Fn 'nico-local-publish-dpu-image "${publish_arguments[@]}"' \
  "$lab_dir/finalize.sh" | tail -n 1 | cut -d: -f1)
pxe_refresh_line=$(grep -Fn 'kubectl patch deployment nico-pxe' \
  "$lab_dir/finalize.sh" | cut -d: -f1)
configure_line=$(grep -Fn '/usr/local/libexec/nico-local-configure-dpf-bfb' \
  "$lab_dir/finalize.sh" | cut -d: -f1)
api_stop_line=$(grep -Fn 'bash /tmp/nico-local-quiesce-deployment nico-system nico-api' \
  "$lab_dir/finalize.sh" | cut -d: -f1)
api_scale_line=$(grep -Fn 'kubectl scale deployment/nico-api -n nico-system' \
  "$lab_dir/finalize.sh" | cut -d: -f1)
api_ready_line=$(grep -Fn 'deployment/nico-api -n nico-system --timeout=15m' \
  "$lab_dir/finalize.sh" | tail -n 1 | cut -d: -f1)
test "$publish_line" -lt "$pxe_refresh_line"
test "$pxe_refresh_line" -lt "$configure_line"
test "$configure_line" -lt "$api_stop_line"
test "$api_stop_line" -lt "$api_scale_line"
test "$api_scale_line" -lt "$api_ready_line"
grep -Fq 'kubectl rollout status deployment/nico-pxe' \
  "$lab_dir/finalize.sh"
grep -Fq 'kubectl rollout restart deployment/nico-pxe' \
  "$lab_dir/finalize.sh"
if grep -Fq -- '--grace-period=0 --force --wait=true' "$lab_dir/finalize.sh"; then
  echo 'Finalization must stop the API before restarting it, not force-delete its pod' >&2
  exit 1
fi
grep -Fq 'nico-local-pxe-artifacts' "$lab_dir/finalize.sh"
grep -Fq 'nico-api did not become ready after applying the built DPU image' \
  "$lab_dir/finalize.sh"
grep -Fq 'kubectl describe pods -n nico-system' "$lab_dir/finalize.sh"
grep -Fq 'kubectl logs deployment/nico-api -n nico-system' "$lab_dir/finalize.sh"
grep -Fq 'kubectl wait bfb/"$dpu_bfb_name"' "$lab_dir/finalize.sh"
grep -Fq "any(.items[]; .spec.dpus.bfb == \$bfb)" "$lab_dir/finalize.sh"

# Failure evidence must survive image-builder cleanup without dumping unrelated
# site configuration. Exercise the actual diagnostic boundary with fake kubectl.
source <(sed -n '/^report_bfb_selection() {/,/^}/p' "$lab_dir/finalize.sh")
diagnostic_kube() {
  case "$1 $2" in
    'get bfbs.provisioning.dpu.nvidia.com')
      printf 'NAME URL\nexisting-bfb https://example.test/default.bfb\n' ;;
    'get dpudeployments') printf 'NAME BFB\nexample-deployment existing-bfb\n' ;;
    'get configmap')
      printf '%s\n' '{"data":{"nico-api-site-config.toml":"[dpf.deployments.bf3]\nbfb_url = \"http://example.test/selected.qcow2\"\nunrelated = \"DO-NOT-PRINT\""}}' ;;
    'get pods') printf 'API-POD-STATE\n' ;;
    'exec -n') printf 'API-MOUNTED-BFB-URL\n' ;;
    *) echo 'unexpected diagnostic request' >&2; return 1 ;;
  esac
}
report_bfb_selection expected-bfb http://example.test/expected.qcow2 \
  diagnostic_kube >"$work_dir/selection-diagnostics" 2>&1
printf '%s\n' \
  '  expected BFB: expected-bfb' \
  '  expected image URL: http://example.test/expected.qcow2' \
  'NAME URL' \
  'existing-bfb https://example.test/default.bfb' \
  'NAME BFB' \
  'example-deployment existing-bfb' \
  'nico-api-site-config.toml' \
  'bfb_url = "http://example.test/selected.qcow2"' \
  'API-POD-STATE' \
  'API-MOUNTED-BFB-URL' >"$work_dir/expected-diagnostics"
cmp "$work_dir/expected-diagnostics" "$work_dir/selection-diagnostics"
diagnostic_kube() { return 1; }
report_bfb_selection expected-bfb http://example.test/expected.qcow2 \
  diagnostic_kube >"$work_dir/unavailable-diagnostics" 2>&1
printf '%s\n' \
  '  expected BFB: expected-bfb' \
  '  expected image URL: http://example.test/expected.qcow2' \
  'warning: could not list BFB selections' \
  'warning: could not read DPUDeployment selections' \
  'warning: could not read configured BFB URLs' \
  'warning: could not inspect NICo API pods' \
  'warning: could not read API-mounted BFB URLs' >"$work_dir/expected-unavailable-diagnostics"
cmp "$work_dir/expected-unavailable-diagnostics" "$work_dir/unavailable-diagnostics"

echo 'DPF BFB selection causes the blank DPU firmware path to consume the built image and bf.cfg medium.'
