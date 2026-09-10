#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 0 ]] || {
  echo "usage: $0" >&2
  exit 2
}

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
cluster=${NICO_LOCAL_DPF_CLUSTER:-carbide-dpf-cluster}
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

configure_hbn_host_namespace() {
  # Configuration changes create a new DPUService revision. Select its actual
  # dual-uplink chart render, not an old DaemonSet still draining during rollout.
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
    echo "timed out waiting for the native dual-uplink HBN render" >&2
    return 1
  }
  daemonset=$(jq -er '.metadata.name' <<<"$daemonset_json")
  resource_version=$(jq -er '.metadata.resourceVersion' <<<"$daemonset_json")

  hbn_image=$(printf '%s' "$daemonset_json" |
    jq -er '.spec.template.spec.containers[] | select(.name == "doca-hbn") | .image')
  hbn_supervisor_config=$(cat -- "$example_dir/dpu/configure-hbn-supervisor.sh")
  dpu_kube create configmap nico-local-hbn-supervisor -n "$namespace" \
    --from-literal="configure.sh=$hbn_supervisor_config" \
    --dry-run=client -o yaml | dpu_kube apply -f - >/dev/null
  cleanup_container=$(jq -cn --arg image "$hbn_image" '{
      name:"nico-local-hbn-supervisor",image:$image,
      command:["/bin/sh","-ec",
        "cp /etc/supervisor/supervisord.conf /prepared/supervisord.conf; sh /configuration/configure.sh /prepared/supervisord.conf; chroot /host /usr/bin/ovs-vsctl set interface p0 mtu_request=9216 -- set interface p1 mtu_request=9216"],
      volumeMounts:[
        {name:"nico-local-hbn-supervisor",mountPath:"/prepared"},
        {name:"nico-local-hbn-supervisor-script",mountPath:"/configuration",readOnly:true},
        {name:"host",mountPath:"/host"}
      ]
    }')
  template=$(printf '%s' "$daemonset_json" | jq -c \
    --argjson cleanup "$cleanup_container" '
    .spec.template |
    .spec.hostPID = true |
    .spec.volumes = (((.spec.volumes // []) |
      map(select(.name != "nico-local-hbn-supervisor" and
        .name != "nico-local-hbn-supervisor-script"))) + [
      {name:"nico-local-hbn-supervisor",emptyDir:{}},
      {name:"nico-local-hbn-supervisor-script",
        configMap:{name:"nico-local-hbn-supervisor"}}
    ]) |
    .spec.containers |= map(
      if .name == "doca-hbn" then
        .volumeMounts = (((.volumeMounts // []) |
          map(select(.name != "nico-local-hbn-supervisor"))) + [{
          name:"nico-local-hbn-supervisor",
          mountPath:"/etc/supervisor/supervisord.conf",
          subPath:"supervisord.conf",readOnly:true
        }])
      else . end
    ) |
    (.spec.initContainers // [] |
      map(select(.name != "nico-local-hbn-supervisor"))) as $existing |
    .spec.initContainers = (
      reduce $existing[] as $container ([];
        if $container.name == "hbn-sidecar" then
          . + [$cleanup, $container]
        else
          . + [$container]
        end) |
      if any(.[]; .name == "nico-local-hbn-supervisor") then .
      else . + [$cleanup] end
    )
  ' | jq -ce -f "$example_dir/dpu/native-hbn-template.jq")
  # Argo owns the chart fields. Add only the modeled-hardware mounts, probes,
  # and preparation container; do not replace a snapshot of its pod template
  # or disable self-healing. ResourceVersion rejects a concurrent chart update.
  hardware_spec=$(jq -ce -f "$example_dir/dpu/native-hbn-hardware-patch.jq" <<<"$template")
  patch=$(jq -cn --arg version "$resource_version" --argjson hardware "$hardware_spec" '
    {metadata:{resourceVersion:$version},spec:{template:{spec:$hardware}}}')
  dpu_kube patch "daemonset/$daemonset" -n "$namespace" --type=strategic \
    --field-manager=nico-local-hardware \
    -p "$patch" >/dev/null
  dpu_kube rollout status "daemonset/$daemonset" -n "$namespace" \
    --timeout=10m >/dev/null
}

configure_virtual_hardware_consumers() {
  daemonset=kube-sriov-device-plugin
  for _attempt in {1..300}; do
    if dpu_kube get "daemonset/$daemonset" -n "$namespace" >/dev/null 2>&1; then
      break
    fi
    sleep 1
  done
  dpu_kube get "daemonset/$daemonset" -n "$namespace" >/dev/null 2>&1 || {
    echo "timed out waiting for DPF SR-IOV device plugin" >&2
    return 1
  }

  # Privileged containers receive a fresh kernel sysfs mount. Real BlueField
  # devices are visible there, but the lab's example-owned bind-mounted sysfs
  # model is not. Expose the DPU host view only to the real DPF device plugin.
  dpu_kube patch "daemonset/$daemonset" -n "$namespace" --type=strategic -p \
    '{"spec":{"template":{"spec":{"containers":[{"name":"kube-sriovdp","volumeMounts":[{"name":"host-sys","mountPath":"/sys","mountPropagation":"HostToContainer"}]}],"volumes":[{"name":"host-sys","hostPath":{"path":"/sys","type":"Directory"}}]}}}}' \
    >/dev/null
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

wait_for_dpu_node() {
  dpu=$1
  for _attempt in {1..900}; do
    if dpu_kube get "node/$dpu" -o name >/dev/null 2>&1; then
      return 0
    fi
    if dpu_json=$(host_kube get "dpu/$dpu" -n "$namespace" -o json 2>/dev/null) &&
      [[ $(printf '%s' "$dpu_json" | jq -r '.status.phase // empty') == Error ]]; then
      message=$(printf '%s' "$dpu_json" | jq -r '
        [.status.conditions[]? | select(.status == "False") | .message]
        | map(select(length > 0)) | first // "DPF entered the Error phase"
      ')
      echo "DPF failed while waiting for tenant node $dpu: $message" >&2
      return 1
    fi
    sleep 1
  done
  echo "timed out waiting for DPF to create tenant node $dpu" >&2
  return 1
}

VM_BIN="$VM_BIN" bash "$example_dir/check-native-stack.sh" false

: "${NICO_LOCAL_OVS_CNI_IMAGE:?Set the immutable image published by cni-image/publish.sh}"
VM_BIN="$VM_BIN" bash "$example_dir/configure-ovs-cni.sh" "$NICO_LOCAL_OVS_CNI_IMAGE"

host_kube wait --for=jsonpath='{.status.phase}'=Ready \
  "dpucluster/$cluster" -n "$namespace" --timeout=15m >/dev/null
verify_runtime_cluster_artifacts

ensure_multus_crd
configure_flannel_interface
configure_virtual_network_attachments
configure_virtual_hardware_consumers
VM_BIN="$VM_BIN" bash "$example_dir/configure-dpf-topology.sh"
# The modeled CNI uplinks supply requested MTU + 50 bytes of IPv4 VXLAN
# headroom. Keep NICo's service-chain MTUs authoritative across recreation.
configure_virtual_host_interface
configure_hbn_host_namespace
configure_dpu_agent_networking

declare -a dpu_names
for number in 1 2 3; do
  serial=$(printf 'MT020000%02d0003' "$number")
  device=$(wait_for_object_name dpudevices \
    ".items[] | select(.spec.serialNumber == \"$serial\") | .metadata.name" \
    "DPUDevice with serial $serial")
  dpu=$(wait_for_object_name dpus \
    ".items[] | select(.spec.dpuDeviceName == \"$device\") | .metadata.name" \
    "DPU allocated to $device")
  dpu_names[$number]=$dpu
done

for number in 1 2 3; do
  dpu=${dpu_names[$number]}
  echo "waiting for DPF to provision $dpu and enroll it in $cluster"
  wait_for_dpu_node "$dpu"
  dpu_kube wait --for=condition=Ready "node/$dpu" --timeout=10m >/dev/null
  host_kube wait --for=jsonpath='{.status.phase}'=Ready \
    "dpu/$dpu" -n "$namespace" --timeout=10m >/dev/null
done

echo "DPF provisioned three DPU VMs, enrolled their nodes, and reported every DPU Ready"
