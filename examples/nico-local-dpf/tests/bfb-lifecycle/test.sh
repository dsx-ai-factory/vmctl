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

publisher_digest=$(printf '%064d' 0 | tr 0 c)
mkdir -p "$work_dir/publisher/source/layers/$publisher_digest"
printf '{"topHash":"sha256:%s"}\n' "$publisher_digest" \
  >"$work_dir/publisher/source/manifest.json"
printf 'test-qcow2-content' \
  >"$work_dir/publisher/source/layers/$publisher_digest/disk.qcow2"
tar -czf "$work_dir/publisher/dpu.vmi" -C "$work_dir/publisher/source" .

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
cp "$layer_dir/dpu-image/layers/$PUBLISHER_DIGEST/disk.qcow2" \
  "$PUBLISHER_STATE/published.qcow2"
FAKE_PUBLISHER
chmod +x "$work_dir/publisher/oci-append"

NICO_LOCAL_DPU_IMAGE_AS_BFB=true \
NICO_LOCAL_INSTALL_IMAGE_METADATA_ROOT=$work_dir/publisher/metadata \
NICO_LOCAL_OCI_APPEND=$work_dir/publisher/oci-append \
PUBLISHER_DIGEST=$publisher_digest \
PUBLISHER_STATE=$work_dir/publisher \
  "$lab_dir/publish-dpu-image.sh" "$work_dir/publisher/dpu.vmi" >/dev/null

test "$(head -c 18 "$work_dir/publisher/published.qcow2")" = test-qcow2-content
test "$(sha256sum "$work_dir/publisher/published.qcow2" | awk '{print $1}')" = \
  "$(cat "$work_dir/publisher/metadata/dpu/layer-sha256")"
strings "$work_dir/publisher/published.qcow2" |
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

expected_url="http://nico-pxe-external.nico-system.svc.cluster.local:8080/public/blobs/internal/dpu-image/layers/$(printf '%064d' 0)/disk.qcow2"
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

# Reapplying the same immutable selection is idempotent.
NICO_LOCAL_PROVISIONING_MODE_FILE=$work_dir/mode \
NICO_LOCAL_DPU_IMAGE_METADATA_DIR=$work_dir/metadata \
NICO_LOCAL_KUBECTL_BIN=$work_dir/kubectl \
NICO_LOCAL_KUBECONFIG=$work_dir/kubeconfig \
  "$lab_dir/configure-dpf-bfb.sh" >/dev/null

grep -Fq 'exec "$firmware_installer"' "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'nico-local-dpf-firmware-installer' "$lab_dir/build-pxe-artifacts.sh"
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
api_delete_line=$(grep -Fn "app.kubernetes.io/component=api,app.kubernetes.io/name=nico-api,pod-template-hash" \
  "$lab_dir/finalize.sh" | tail -n 1 | cut -d: -f1)
api_ready_line=$(grep -Fn 'deployment/nico-api -n nico-system --timeout=15m' \
  "$lab_dir/finalize.sh" | tail -n 1 | cut -d: -f1)
test "$publish_line" -lt "$pxe_refresh_line"
test "$pxe_refresh_line" -lt "$configure_line"
test "$configure_line" -lt "$api_delete_line"
test "$api_delete_line" -lt "$api_ready_line"
grep -Fq 'kubectl rollout status deployment/nico-pxe' \
  "$lab_dir/finalize.sh"
grep -Fq 'kubectl rollout restart deployment/nico-pxe' \
  "$lab_dir/finalize.sh"
grep -Fq -- '--grace-period=0 --force --wait=true' \
  "$lab_dir/finalize.sh"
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
