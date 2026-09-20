#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 0 ]] || {
  echo "usage: $0" >&2
  exit 2
}

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"
repo_root=$(cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
cluster=${NICO_LOCAL_DPF_CLUSTER:-carbide-dpf-cluster}
wait_seconds=${NICO_LOCAL_DPF_WAIT_SECONDS:-2700}
[[ $wait_seconds =~ ^[1-9][0-9]*$ ]] || {
  echo 'NICO_LOCAL_DPF_WAIT_SECONDS must be positive decimal seconds' >&2
  exit 1
}
host_kubectl=$example_dir/guest-kubectl.sh
dpu_kubectl=$example_dir/guest-dpu-kubectl.sh

host_kube() {
  VM_BIN="$VM_BIN" "$host_kubectl" "$@"
}

dpu_kube() {
  VM_BIN="$VM_BIN" "$dpu_kubectl" "$@"
}

verify_runtime_cluster_artifacts() {
  expected_vip=192.168.50.232
  stale_vip=192.168.49.232

  cluster_json=$(host_kube get "dpucluster/$cluster" -n "$namespace" -o json)
  [[ $(printf '%s' "$cluster_json" | jq -r \
    '.spec.clusterEndpoint.keepalived.vip') == "$expected_vip" ]] || {
    echo "DPUCluster was not created from the runtime topology" >&2
    return 1
  }

  kubeadm_config=$(host_kube get configmap "$cluster-kubeadmconfig" \
    -n "$namespace" -o json)
  printf '%s' "$kubeadm_config" | jq -er --arg vip "$expected_vip" \
    '.data | tostring | contains($vip)' >/dev/null || {
    echo "tenant kubeadm configuration does not use the runtime DPU cluster VIP" >&2
    return 1
  }
  if printf '%s' "$kubeadm_config" | jq -er --arg vip "$stale_vip" \
      '.data | tostring | contains($vip)' >/dev/null; then
    echo "tenant kubeadm configuration retained the image-time DPU cluster VIP" >&2
    return 1
  fi

  tenant_deployment=$(host_kube get deployment "$cluster" \
    -n "$namespace" -o json)
  printf '%s' "$tenant_deployment" | jq -e --arg expected \
    "--advertise-address=$expected_vip" \
    'any(.spec.template.spec.containers[]?.args[]?; . == $expected)' \
    >/dev/null || {
    echo "tenant API deployment does not advertise the runtime DPU cluster VIP" >&2
    return 1
  }

  keepalived=$(host_kube get daemonset "$cluster-keepalived" \
    -n "$namespace" -o json)
  printf '%s' "$keepalived" | jq -e --arg vip "$expected_vip" \
    'any(.spec.template.spec.initContainers[]?.env[]?;
      .name == "VIRTUAL_IP" and .value == $vip)' >/dev/null || {
    echo "DPF keepalived does not use the runtime DPU cluster VIP" >&2
    return 1
  }

  admin_kubeconfig=$(host_kube get secret "$cluster-admin-kubeconfig" \
    -n "$namespace" -o json)
  if ! printf '%s' "$admin_kubeconfig" | jq -e --arg endpoint \
      "https://$expected_vip:" \
      'any(.data[]; (@base64d | contains($endpoint)))' >/dev/null; then
    echo "tenant admin kubeconfig does not use the runtime DPU cluster VIP" >&2
    return 1
  fi
}

wait_for_application_idle() {
  application=$1
  for _attempt in {1..360}; do
    if application_json=$(host_kube get application "$application" \
        -n "$namespace" -o json 2>/dev/null) &&
      printf '%s' "$application_json" | jq -e '.operation == null' >/dev/null; then
      return 0
    fi
    sleep 1
  done
  echo "timed out waiting for Argo CD application $application to become idle" >&2
  return 1
}

ensure_multus_crd() {
  crd=network-attachment-definitions.k8s.cni.cncf.io
  application=$cluster-multus
  if dpu_kube get "crd/$crd" >/dev/null 2>&1; then
    return 0
  fi

  for _attempt in {1..300}; do
    if host_kube get "application/$application" -n "$namespace" \
        >/dev/null 2>&1; then
      break
    fi
    sleep 1
  done
  host_kube get "application/$application" -n "$namespace" >/dev/null 2>&1 || {
    echo "timed out waiting for DPF Multus application $application" >&2
    return 1
  }

  # Argo CD can exhaust the application's automatic retries while dry-running
  # the NetworkAttachmentDefinition before discovering the CRD rendered by the
  # same upstream chart. Ask Argo CD to sync that chart-owned CRD first, then
  # request the ordinary full sync. No tenant manifest is applied by the host.
  wait_for_application_idle "$application"
  host_kube patch "application/$application" -n "$namespace" --type=merge -p \
    '{"operation":{"sync":{"resources":[{"group":"apiextensions.k8s.io","kind":"CustomResourceDefinition","name":"network-attachment-definitions.k8s.cni.cncf.io"}]}}}' \
    >/dev/null
  dpu_kube wait --for=condition=Established "crd/$crd" --timeout=5m >/dev/null

  wait_for_application_idle "$application"
  host_kube patch "application/$application" -n "$namespace" --type=merge \
    -p '{"operation":{"sync":{"prune":true}}}' >/dev/null
  host_kube wait --for=jsonpath='{.status.sync.status}'=Synced \
    "application/$application" -n "$namespace" --timeout=5m >/dev/null
  host_kube wait --for=jsonpath='{.status.health.status}'=Healthy \
    "application/$application" -n "$namespace" --timeout=5m >/dev/null
}

wait_for_dpu_daemonset() {
  selector=$1
  description=$2
  for _attempt in {1..300}; do
    daemonset_json=$(dpu_kube get daemonsets -n "$namespace" -l "$selector" \
      -o json 2>/dev/null) || {
      sleep 1
      continue
    }
    daemonset=$(printf '%s' "$daemonset_json" | jq -r '
      [.items[] | select(.metadata.deletionTimestamp == null)] as $eligible |
      ([$eligible[] | select((.status.desiredNumberScheduled // 0) > 0)][0]
        // $eligible[0]).metadata.name // empty
    ')
    if [[ -n "$daemonset" ]]; then
      printf '%s\n' "$daemonset"
      return 0
    fi
    sleep 1
  done
  echo "timed out waiting for $description" >&2
  return 1
}

configure_flannel_interface() {
  service_json=
  for _attempt in {1..300}; do
    if service_json=$(host_kube get dpuservice/flannel -n "$namespace" -o json 2>/dev/null); then
      break
    fi
    sleep 1
  done
  [[ -n "$service_json" ]] || {
    echo "timed out waiting for DPF Flannel DPUService" >&2
    return 1
  }

  # Configure the chart owner. DPF restores Argo selfHeal, so patching the
  # generated DaemonSet loses this setting and selects QEMU's NAT interface.
  flannel_args=$(printf '%s' "$service_json" | jq -cer '
    (.spec.helmChart.values.flannel.flannel.args // ["--ip-masq","--kube-subnet-mgr"])
    | map(select(. != "--iface=oob_net0")) + ["--iface=oob_net0"]
  ')
  patch=$(jq -cn --argjson args "$flannel_args" \
    '{spec:{helmChart:{values:{flannel:{flannel:{args:$args}}}}}}')
  host_kube patch dpuservice/flannel -n "$namespace" \
    --type=merge -p "$patch" >/dev/null
}

configure_dpu_agent_networking() {
  daemonset=$(wait_for_dpu_daemonset \
    app.kubernetes.io/name=nico-dpu-agent 'NICo DPU agent DaemonSet')
  daemonset_json=$(dpu_kube get "daemonset/$daemonset" -n "$namespace" -o json)
  native_nvue_env=$(printf '%s' "$daemonset_json" |
    jq -ce -f "$example_dir/dpu/native-agent-env.jq")
  native_hbn_service=$(printf '%s' "$native_nvue_env" | jq -er \
    '.[] | select(.name == "NVUE_HTTPS_ADDRESS") | .value | split(".")[0]')
  native_service_json=$(dpu_kube get "service/$native_hbn_service" -n "$namespace" -o json)
  printf '%s' "$native_service_json" | jq -e -f "$example_dir/dpu/native-hbn-service.jq" >/dev/null || {
    echo 'Native NVUE Service must route each DPU agent to its node-local HBN pod.' >&2
    echo "  service: $namespace/$native_hbn_service" >&2
    echo '  hint: Restore the generated HBN Service with internalTrafficPolicy: Local before redirecting the agent.' >&2
    return 1
  }
  # Restore the chart's arguments, not the live template's previous example
  # override. A chart-owned config path can carry signing configuration; only
  # the example's per-node machine-identity host mount must disappear.
  agent_args=$(printf '%s' "$daemonset_json" | jq -ce '
    .metadata.annotations["kubectl.kubernetes.io/last-applied-configuration"]
    | fromjson
    | [.spec.template.spec.containers[]
      | select(.name == "nico-dpu-agent") | .args]
    | if length == 1 and (.[0] | type == "array") then .[0]
      else error("expected chart-owned NICo DPU-agent arguments") end
  ')
  # The former loopback NVUE shim required host networking. Native HBN uses
  # a node-local Kubernetes Service; retain the chart's pod network and DNS.
  # Forcing hostNetwork while Argo restores ClusterFirst breaks Service DNS.
  agent_network=$(printf '%s' "$daemonset_json" | jq -ce '
    .metadata.annotations["kubectl.kubernetes.io/last-applied-configuration"]
    | fromjson | .spec.template.spec
    | {hostNetwork:(.hostNetwork // null), dnsPolicy:(.dnsPolicy // "ClusterFirst"),
       automountServiceAccountToken:.automountServiceAccountToken}
  ')
  # Kubernetes merges volumeMounts by mountPath, not by volume name. Omit
  # removals when the current chart has no legacy example identity mount.
  identity_mount_removals=$(printf '%s' "$daemonset_json" | jq -ce '
    [.spec.template.spec.containers[] | select(.name == "nico-dpu-agent") |
      .volumeMounts[]? | select(.name == "nico-machine-identity") |
      {name,mountPath,"$patch":"delete"}]
  ')
  patch=$(jq -cn --argjson args "$agent_args" --argjson env "$native_nvue_env" \
    --argjson removals "$identity_mount_removals" --argjson network "$agent_network" '
    {spec:{template:{spec:($network + {
      containers:[{
        name:"nico-dpu-agent",
        args:$args,
        env:$env,
        volumeMounts:$removals
      }],
      volumes:[{
        name:"nico-machine-identity",
        "$patch":"delete"
      }]
    })}}}
  ')
  dpu_kube patch "daemonset/$daemonset" -n "$namespace" \
    --type=strategic -p "$patch" >/dev/null
}

configure_virtual_network_attachments() {
  # The example-owned CNI adapts modeled SFs at the hardware boundary. Keep
  # DPF's rendered network definitions unchanged, including their dpdk type.
  for attachment in mybrhbn mybrsfc mybrsfc-dhcp mybrsfc-fmds; do
    for _attempt in {1..300}; do
      if attachment_json=$(dpu_kube get \
          "network-attachment-definition/$attachment" -n "$namespace" \
          -o json 2>/dev/null); then
        break
      fi
      sleep 1
    done
    [[ -n "${attachment_json:-}" ]] || {
      echo "timed out waiting for DPF network attachment $attachment" >&2
      return 1
    }
    printf '%s' "$attachment_json" | jq -e '
      .spec.config | fromjson | .type == "ovs" or any(.plugins[]?; .type == "ovs")
    ' >/dev/null || {
      echo "network attachment $attachment has no OVS plugin" >&2
      return 1
    }
    unset attachment_json
  done
}

configure_virtual_host_interface() {
  for _attempt in {1..300}; do
    host_interfaces=$(host_kube get dpuserviceinterfaces -n "$namespace" -o json) || return
    target_interfaces=$(dpu_kube get serviceinterfacesets -n "$namespace" -o json) || return
    if jq -e -f "$example_dir/dpu/native-host-interfaces.jq" <<<"$host_interfaces" >/dev/null &&
      jq -e -f "$example_dir/dpu/native-host-interfaces.jq" <<<"$target_interfaces" >/dev/null; then
      return 0
    fi
    sleep 1
  done
  echo "timed out waiting for NICo's typed PF/VF intercept interfaces" >&2
  echo '  hint: configure vmaas_config.bridging in the site TOML; do not patch generated interfaces' >&2
  return 1
}

wait_for_hbn_hardware() {
  # NICo/DPF/Argo own the entire render, including the source-owned lab chart.
  # Never repair a Pod or DaemonSet after creation (including in upstream tests).
  local daemonsets daemonset_json daemonset
  daemonset_json=
  for _attempt in {1..300}; do
    daemonsets=$(dpu_kube get daemonsets -l app.kubernetes.io/name=hbn \
      -n "$namespace" -o json) || {
      sleep 1
      continue
    }
    daemonset_json=$(jq -c -f "$example_dir/dpu/native-hbn-daemonset.jq" <<<"$daemonsets")
    [[ -z "$daemonset_json" ]] || break
    sleep 1
  done
  [[ -n "$daemonset_json" ]] || {
    echo "timed out waiting for the dual-uplink HBN chart render" >&2
    return 1
  }
  if ! jq -e -f "$example_dir/dpu/hbn-hardware-ready.jq" <<<"$daemonset_json" >/dev/null; then
    echo "HBN was rendered without the example hardware chart" >&2
    echo "  hint: publish src/hbn-chart, select it in NICo site configuration, then restart NICo; do not patch the DaemonSet" >&2
    return 1
  fi
  daemonset=$(jq -er '.metadata.name' <<<"$daemonset_json")
  dpu_kube rollout status "daemonset/$daemonset" -n "$namespace" \
    --timeout="${wait_seconds}s" >/dev/null
}

wait_for_virtual_hardware_consumers() {
  local component daemonset document
  # The charts put name=... on Pods, not on the DaemonSets themselves.
  for component in sriov-device-plugin sfc-controller; do
    daemonset=$(wait_for_dpu_daemonset "app.kubernetes.io/name=$component" "$component")
    document=$(dpu_kube get "daemonset/$daemonset" -n "$namespace" -o json)
    if ! jq -e '.spec.template.spec |
        any(.volumes[]; .name == "nico-host-sys" and .hostPath.path == "/sys") and
        any(.containers[].volumeMounts[]; .name == "nico-host-sys" and
          .mountPath == "/sys" and .readOnly == true and .mountPropagation == "HostToContainer")
      ' <<<"$document" >/dev/null; then
      echo "$component is missing its chart-owned modeled sysfs mount" >&2
      echo "  hint: select src/dpu-hardware-chart through DPFOperatorConfig; do not patch the DaemonSet" >&2
      return 1
    fi
    dpu_kube rollout status "daemonset/$daemonset" -n "$namespace" --timeout="${wait_seconds}s" >/dev/null
  done
}

wait_for_object_name() {
  resource=$1
  jq_filter=$2
  description=$3
  for _attempt in {1..900}; do
    if ! objects=$(host_kube get "$resource" -n "$namespace" -o json 2>/dev/null); then
      echo "warning: could not list $resource while waiting for $description" >&2
      sleep 1
      continue
    fi
    object_name=$(printf '%s' "$objects" | jq -r "[$jq_filter][0] // empty")
    if [[ -n "$object_name" ]]; then
      printf '%s\n' "$object_name"
      return 0
    fi
    sleep 1
  done
  echo "timed out waiting for $description" >&2
  return 1
}

dpf_enrollment_query() {
  local deadline=$1 kubectl=$2 now budget
  shift 2
  now=$(date +%s) || return 1
  budget=$((deadline - now))
  (( budget > 0 )) || return 124
  (( budget <= 30 )) || budget=30
  # Bound the complete vm/SSH call as well as the Kubernetes request. Allow
  # at most one additional second to terminate an unresponsive client.
  VM_BIN="$VM_BIN" timeout --kill-after=1s "${budget}s" "$kubectl" \
    --request-timeout="${budget}s" "$@"
}

wait_for_dpu_node() {
  local dpu=$1 wait_seconds=${NICO_LOCAL_DPF_ENROLL_WAIT_SECONDS:-3600}
  local started deadline now next_report remaining delay dpu_json node_name
  local phase previous_phase= message
  [[ $wait_seconds =~ ^[1-9][0-9]*$ ]] || {
    echo 'NICO_LOCAL_DPF_ENROLL_WAIT_SECONDS must be positive decimal seconds' >&2
    return 1
  }
  started=$(date +%s) || return 1
  deadline=$((started + wait_seconds))
  next_report=$started
  printf 'Waiting for DPF tenant node %s (deadline %ss)\n' "$dpu" "$wait_seconds"
  while :; do
    now=$(date +%s) || return 1
    (( now < deadline )) || break
    phase=unavailable
    if dpu_json=$(dpf_enrollment_query "$deadline" "$host_kubectl" \
        get "dpu/$dpu" -n "$namespace" -o json); then
      phase=$(jq -r '.status.phase // "Unknown"' <<<"$dpu_json") || return 1
      if [[ $phase == Error ]]; then
        message=$(jq -r '
          [.status.conditions[]? | select(.status == "False") | .message]
          | map(select(length > 0)) | first // "DPF entered the Error phase"
        ' <<<"$dpu_json") || return 1
        echo "DPF failed while waiting for tenant node $dpu: $message" >&2
        return 1
      fi
    else
      printf 'warning: could not read DPF phase for %s; retrying within deadline\n' "$dpu" >&2
    fi
    now=$(date +%s) || return 1
    (( now < deadline )) || break
    if [[ $phase != "$previous_phase" ]] || (( now >= next_report )); then
      printf 'Waiting for %s: phase=%s elapsed=%ss remaining=%ss\n' \
        "$dpu" "$phase" "$((now - started))" "$((deadline - now))"
      previous_phase=$phase
      next_report=$((now + 30))
    fi
    if [[ $phase != unavailable ]]; then
      if node_name=$(dpf_enrollment_query "$deadline" "$dpu_kubectl" \
          get "node/$dpu" --ignore-not-found -o name); then
        now=$(date +%s) || return 1
        if [[ $node_name == "node/$dpu" ]] && (( now < deadline )); then
          return 0
        fi
      else
        printf 'warning: could not query tenant node %s; retrying within deadline\n' "$dpu" >&2
      fi
    fi
    now=$(date +%s) || return 1
    remaining=$((deadline - now))
    (( remaining > 0 )) || break
    delay=5
    (( delay <= remaining )) || delay=$remaining
    sleep "$delay" || return 1
  done
  echo "timed out after ${wait_seconds}s waiting for DPF to create tenant node $dpu" >&2
  return 1
}

VM_BIN="$VM_BIN" bash "$example_dir/check-native-stack.sh" false

: "${NICO_LOCAL_OVS_CNI_IMAGE:?Set the immutable image published by cni-image/publish.sh}"
VM_BIN="$VM_BIN" bash "$example_dir/configure-ovs-cni.sh" "$NICO_LOCAL_OVS_CNI_IMAGE"

host_kube wait --for=jsonpath='{.status.phase}'=Ready \
  "dpucluster/$cluster" -n "$namespace" --timeout="${wait_seconds}s" >/dev/null
verify_runtime_cluster_artifacts

ensure_multus_crd
configure_flannel_interface
configure_virtual_network_attachments
wait_for_virtual_hardware_consumers
VM_BIN="$VM_BIN" bash "$example_dir/configure-dpf-topology.sh"
# The modeled CNI uplinks supply requested MTU + 50 bytes of IPv4 VXLAN
# headroom. Keep NICo's service-chain MTUs authoritative across recreation.
configure_virtual_host_interface
wait_for_hbn_hardware
configure_dpu_agent_networking

declare -a dpu_names
for number in $host_numbers; do
  serial=$(printf 'MT020000%02d0003' "$number")
  device=$(wait_for_object_name dpudevices \
    ".items[] | select(.spec.serialNumber == \"$serial\") | .metadata.name" \
    "DPUDevice with serial $serial")
  dpu=$(wait_for_object_name dpus \
    ".items[] | select(.spec.dpuDeviceName == \"$device\") | .metadata.name" \
    "DPU allocated to $device")
  dpu_names[$number]=$dpu
done

for number in $host_numbers; do
  dpu=${dpu_names[$number]}
  echo "waiting for DPF to provision $dpu and enroll it in $cluster"
  wait_for_dpu_node "$dpu"
  dpu_kube wait --for=condition=Ready "node/$dpu" --timeout="${wait_seconds}s" >/dev/null
  host_kube wait --for=jsonpath='{.status.phase}'=Ready \
    "dpu/$dpu" -n "$namespace" --timeout="${wait_seconds}s" >/dev/null
done

echo "DPF provisioned $NICO_LOCAL_HOST_COUNT DPU VMs, enrolled their nodes, and reported every DPU Ready"
