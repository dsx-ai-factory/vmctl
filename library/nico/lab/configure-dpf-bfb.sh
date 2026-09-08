#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Select the built DPU image through NICo's supported DPF deployment config.
# This must run after each Helm writer of the site ConfigMap and before NICo's
# startup-only DPF initialization. NICo then materializes the BFB and updates
# the DPUDeployment when nico-api starts.
set -euo pipefail

provisioning_mode_file=${NICO_LOCAL_PROVISIONING_MODE_FILE:-/usr/share/nico/provisioning-mode}
[[ $(<"$provisioning_mode_file") == dpf ]] || exit 0

metadata_dir=${NICO_LOCAL_DPU_IMAGE_METADATA_DIR:-/usr/share/nico-local/install-images/dpu}
kubectl=${NICO_LOCAL_KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${NICO_LOCAL_KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
configmap=${NICO_LOCAL_SITE_CONFIGMAP:-nico-api-site-config-files}
namespace=${NICO_LOCAL_NICO_NAMESPACE:-nico-system}
image_origin=${NICO_LOCAL_DPU_IMAGE_ORIGIN:-http://nico-pxe-external.nico-system.svc.cluster.local:8080/public/blobs/internal/dpu-image}

[[ -d "$metadata_dir" ]] || {
  echo "NICo-local DPU install metadata is unavailable: $metadata_dir" >&2
  exit 1
}
top_hash=$(<"$metadata_dir/top-hash")
top_digest=${top_hash#sha256:}
image_sha=$(<"$metadata_dir/layer-sha256")
for digest in "$top_digest" "$image_sha"; do
  [[ "$digest" =~ ^[0-9a-f]{64}$ ]] || {
    echo "NICo-local DPU install metadata contains an invalid digest" >&2
    exit 1
  }
done
image_url="$image_origin/layers/$top_digest/disk.qcow2"

kube() { "$kubectl" --kubeconfig "$kubeconfig" "$@"; }
configuration=$(kube get configmap "$configmap" -n "$namespace" -o json)
configured=$(jq -r --arg url "$image_url" '
  def missing_bf3_fields($seen):
    (if $seen.flavor_name then [] else
      ["flavor_name = \"carbide-dpu-flavor\""] end) +
    (if $seen.deployment_name then [] else
      ["deployment_name = \"nico-deployment-v2\""] end) +
    (if $seen.node_label_key then [] else
      ["node_label_key = \"carbide.nvidia.com/controlled.node.v2\""] end);
  def configure_dpf_bfb:
    if test("(?m)^[ \\t]*\\[dpf\\.deployments\\.bf3\\][ \\t]*(?:#.*)?$") then
      # The lab owns only the BFB URL. Retain explicit deployment names,
      # labels, service overrides, and every unrelated table. The three names
      # are required whenever the table is materialized, so complete a partial
      # table with the documented NICo built-in defaults.
      split("\n") |
      reduce .[] as $line (
        {lines: [], in_bf3: false, seen: {}};
        if ($line | test("^[ \\t]*\\[dpf\\.deployments\\.bf3\\][ \\t]*(?:#.*)?$")) then
          (if .in_bf3 then .lines += missing_bf3_fields(.seen) else . end) |
          .lines += ["[dpf.deployments.bf3]", "bfb_url = \"" + $url + "\""] |
          .in_bf3 = true |
          .seen = {}
        elif ($line | test("^[ \\t]*\\[")) then
          (if .in_bf3 then .lines += missing_bf3_fields(.seen) else . end) |
          .lines += [$line] |
          .in_bf3 = false
        elif .in_bf3 and ($line | test("^[ \\t]*bfb_url[ \\t]*=")) then
          .
        elif .in_bf3 and ($line | test("^[ \\t]*flavor_name[ \\t]*=")) then
          .lines += [$line] |
          .seen.flavor_name = true
        elif .in_bf3 and ($line | test("^[ \\t]*deployment_name[ \\t]*=")) then
          .lines += [$line] |
          .seen.deployment_name = true
        elif .in_bf3 and ($line | test("^[ \\t]*node_label_key[ \\t]*=")) then
          .lines += [$line] |
          .seen.node_label_key = true
        else
          .lines += [$line]
        end
      ) |
      (if .in_bf3 then .lines += missing_bf3_fields(.seen) else . end) |
      .lines | join("\n")
    elif test("(?m)^[ \\t]*\\[dpf\\.dpu_agent_bootstrap_ca\\][ \\t]*$") then
      sub("(?m)^[ \\t]*\\[dpf\\.dpu_agent_bootstrap_ca\\][ \\t]*$";
        "[dpf.deployments.bf3]\n" +
        "bfb_url = \"" + $url + "\"\n" +
        "flavor_name = \"carbide-dpu-flavor\"\n" +
        "deployment_name = \"nico-deployment-v2\"\n" +
        "node_label_key = \"carbide.nvidia.com/controlled.node.v2\"\n\n" +
        "[dpf.dpu_agent_bootstrap_ca]")
    else
      error("dpf.dpu_agent_bootstrap_ca anchor is missing")
    end;
  .data |= with_entries(
    if (.key | endswith("site-config.toml")) then .value |= configure_dpf_bfb else . end
  )
' <<<"$configuration")
printf '%s\n' "$configured" | kube apply -f - >/dev/null

site_configs=$(kube get configmap "$configmap" -n "$namespace" -o json)
jq -e --arg url "$image_url" '
  def bf3_table:
    split("\n") |
    reduce .[] as $line (
      {lines: [], in_bf3: false};
      if ($line | test("^[ \\t]*\\[dpf\\.deployments\\.bf3\\][ \\t]*(?:#.*)?$")) then
        .lines += [$line] |
        .in_bf3 = true
      elif .in_bf3 and ($line | test("^[ \\t]*\\[")) then
        .in_bf3 = false
      elif .in_bf3 then
        .lines += [$line]
      else
        .
      end
    ) |
    .lines | join("\n");
  [.data | to_entries[] | select(.key | endswith("site-config.toml"))] as $configs |
  ($configs | length) > 0 and
  all($configs[];
    (.value | bf3_table) as $table |
    ($table | contains("bfb_url = \"" + $url + "\"")) and
    ($table | test("(?m)^[ \\t]*flavor_name[ \\t]*=")) and
    ($table | test("(?m)^[ \\t]*deployment_name[ \\t]*=")) and
    ($table | test("(?m)^[ \\t]*node_label_key[ \\t]*="))
  )
' <<<"$site_configs" >/dev/null || {
  echo "NICo-local could not verify its DPF BFB configuration" >&2
  exit 1
}

echo "configured NICo DPF deployment to install the built DPU image through BFB"
