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
      ([.items[] | select((.status.desiredNumberScheduled // 0) > 0)][0]
        // .items[0]).metadata.name // empty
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

application_for_daemonset() {
  daemonset_json=$1
  printf '%s' "$daemonset_json" | jq -er '
    .metadata.annotations["argocd.argoproj.io/tracking-id"]
    | split(":")[0]
  '
}

disable_application_self_heal() {
  application=$1
  host_kube patch "application/$application" -n "$namespace" --type=merge \
    -p '{"spec":{"syncPolicy":{"automated":{"selfHeal":false}}}}' >/dev/null
}

configure_flannel_interface() {
  daemonset=kube-flannel-ds
  for _attempt in {1..300}; do
    if dpu_kube get "daemonset/$daemonset" -n "$namespace" >/dev/null 2>&1; then
      break
    fi
    sleep 1
  done
  dpu_kube get "daemonset/$daemonset" -n "$namespace" >/dev/null 2>&1 || {
    echo "timed out waiting for DPF flannel DaemonSet" >&2
    return 1
  }

  disable_application_self_heal "$cluster-flannel"
  daemonset_json=$(dpu_kube get "daemonset/$daemonset" -n "$namespace" -o json)
  flannel_command=$(printf '%s' "$daemonset_json" | jq -cer '
    [.spec.template.spec.containers[]
      | select(.name == "kube-flannel")
      | .command
      | map(select(. != "--iface=oob_net0")) + ["--iface=oob_net0"]][0]
  ')
  patch=$(jq -cn --argjson command "$flannel_command" '{spec:{template:{spec:{
    containers:[{name:"kube-flannel",command:$command}]
  }}}}')
  dpu_kube patch "daemonset/$daemonset" -n "$namespace" \
    --type=strategic -p "$patch" >/dev/null
}

configure_dpu_agent_machine_identity() {
  daemonset=$(wait_for_dpu_daemonset \
    app.kubernetes.io/name=nico-dpu-agent 'NICo DPU agent DaemonSet')
  daemonset_json=$(dpu_kube get "daemonset/$daemonset" -n "$namespace" -o json)
  application=$(application_for_daemonset "$daemonset_json")
  disable_application_self_heal "$application"
  agent_args=$(printf '%s' "$daemonset_json" | jq -c '
    [.spec.template.spec.containers[]
      | select(.name == "nico-dpu-agent")
      | .args
      | ["--config-path=/etc/forge/config.toml"]
        + map(select(. != "--config-path=/etc/forge/config.toml"))][0]
  ')
  patch=$(jq -cn --argjson args "$agent_args" '
    {spec:{template:{spec:{
      hostNetwork:true,
      dnsPolicy:"ClusterFirstWithHostNet",
      automountServiceAccountToken:false,
      containers:[{
        name:"nico-dpu-agent",
        args:$args,
        volumeMounts:[{
          name:"nico-machine-identity",
          mountPath:"/etc/forge",
          readOnly:true
        }]
      }],
      volumes:[{
        name:"nico-machine-identity",
        hostPath:{path:"/etc/forge",type:"Directory"}
      }]
    }}}}
  ')
  dpu_kube patch "daemonset/$daemonset" -n "$namespace" \
    --type=strategic -p "$patch" >/dev/null
}

configure_virtual_network_attachments() {
  disable_application_self_heal "$cluster-multus"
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
    config=$(printf '%s' "$attachment_json" | jq -er '
      .spec.config | fromjson |
      if .type == "ovs" then
        .interface_type = "system"
      elif .plugins then
        .plugins |= map(if .type == "ovs" then .interface_type = "system" else . end)
      else
        error("network attachment has no OVS plugin")
      end | tojson
    ')
    patch=$(jq -cn --arg config "$config" '{spec:{config:$config}}')
    dpu_kube patch "network-attachment-definition/$attachment" \
      -n "$namespace" --type=merge -p "$patch" >/dev/null
    unset attachment_json
  done
}

configure_service_networks() {
  selector=$1
  description=$2
  daemonset=$(wait_for_dpu_daemonset "$selector" "$description")
  daemonset_json=$(dpu_kube get "daemonset/$daemonset" -n "$namespace" -o json)
  application=$(application_for_daemonset "$daemonset_json")
  disable_application_self_heal "$application"

  application_json=$(host_kube get "application/$application" -n "$namespace" -o json)
  service_networks=$(printf '%s' "$application_json" | jq -er '
    .spec.source.helm.valuesObject.serviceDaemonSet.annotations[
      "k8s.v1.cni.cncf.io/networks"]
  ' | "$example_dir/dpu/filter-service-networks.sh")
  application_patch=$(jq -cn --arg networks "$service_networks" '
    {spec:{source:{helm:{valuesObject:{serviceDaemonSet:{annotations:{
      "k8s.v1.cni.cncf.io/networks":$networks
    }}}}}}}
  ')
  host_kube patch "application/$application" -n "$namespace" --type=merge \
    -p "$application_patch" >/dev/null

  for _attempt in {1..300}; do
    daemonset_json=$(dpu_kube get "daemonset/$daemonset" -n "$namespace" \
      -o json 2>/dev/null) || {
      sleep 1
      continue
    }
    rendered_networks=$(printf '%s' "$daemonset_json" | jq -r '
      .spec.template.metadata.annotations["k8s.v1.cni.cncf.io/networks"] // ""
    ')
    if [[ "$rendered_networks" == "$service_networks" ]]; then
      dpu_kube rollout status "daemonset/$daemonset" -n "$namespace" \
        --timeout=10m >/dev/null
      return 0
    fi
    sleep 1
  done
  echo "timed out waiting for $description network configuration" >&2
  return 1
}

configure_virtual_host_interface() {
  for _attempt in {1..300}; do
    if host_kube get dpuserviceinterface/pf0hpf -n "$namespace" \
        >/dev/null 2>&1; then
      break
    fi
    sleep 1
  done
  host_kube get dpuserviceinterface/pf0hpf -n "$namespace" >/dev/null 2>&1 || {
    echo "timed out waiting for DPF host PF service interface" >&2
    return 1
  }

  # A VM has a real host-facing netdev but no mlx5 devlink PF representor.
  # Use DPF's native patch interface to join the modeled host-link bridge
  # to the real service chain instead of synthesizing kernel devlink state or
  # programming br-sfc behind DPF's controller. The peer bridge is a
  # transparent hardware link; real HBN owns all tenant network behavior.
  patch=$(jq -cn '{spec:{template:{spec:{template:{spec:{
    interfaceType:"patch",
    patch:{peerBridge:"br-vpc",peerPatchName:"pf0hpf_if"},
    pf:null
  }}}}}}')
  host_kube patch dpuserviceinterface/pf0hpf -n "$namespace" \
    --type=merge -p "$patch" >/dev/null

  for _attempt in {1..300}; do
    if dpu_kube get serviceinterfaceset/pf0hpf -n "$namespace" \
        >/dev/null 2>&1; then
      break
    fi
    sleep 1
  done
  dpu_kube get serviceinterfaceset/pf0hpf -n "$namespace" >/dev/null 2>&1 || {
    echo "timed out waiting for target-cluster host PF service interface" >&2
    return 1
  }
  patch=$(jq -cn '{spec:{template:{spec:{
    interfaceType:"patch",
    patch:{peerBridge:"br-vpc",peerPatchName:"pf0hpf_if"},
    pf:null
  }}}')
  dpu_kube patch serviceinterfaceset/pf0hpf -n "$namespace" \
    --type=merge -p "$patch" >/dev/null
}

configure_hbn_host_namespace() {
  daemonset=$(wait_for_dpu_daemonset \
    app.kubernetes.io/name=hbn 'HBN DaemonSet')
  daemonset_json=$(dpu_kube get "daemonset/$daemonset" -n "$namespace" -o json)
  application=$(application_for_daemonset "$daemonset_json")
  disable_application_self_heal "$application"

  application_json=$(host_kube get "application/$application" -n "$namespace" -o json)
  hbn_networks=$(printf '%s' "$application_json" | jq -er '
    .spec.source.helm.valuesObject.serviceDaemonSet.annotations[
      "k8s.v1.cni.cncf.io/networks"]
  ' | "$example_dir/dpu/filter-hbn-networks.sh")
  hbn_startup=$(printf '%s' "$application_json" | jq -r \
    '.spec.source.helm.valuesObject.configuration.startupYAMLJ2' | \
    "$example_dir/dpu/filter-hbn-startup.sh")
  hbn_sf_count=$(printf '%s' "$hbn_networks" | jq 'length')
  application_patch=$(jq -cn --arg networks "$hbn_networks" \
    --arg startup "$hbn_startup" --argjson sf_count "$hbn_sf_count" '
    {spec:{source:{helm:{valuesObject:{
      configuration:{startupYAMLJ2:$startup},
      resources:{"nvidia.com/bf_sf":$sf_count},
      serviceDaemonSet:{annotations:{
        "k8s.v1.cni.cncf.io/networks":$networks
      }}
    }}}}}
  ')
  host_kube patch "application/$application" -n "$namespace" --type=merge \
    -p "$application_patch" >/dev/null

  for _attempt in {1..300}; do
    daemonset_json=$(dpu_kube get "daemonset/$daemonset" -n "$namespace" \
      -o json 2>/dev/null) || {
      sleep 1
      continue
    }
    rendered_networks=$(printf '%s' "$daemonset_json" | jq -r '
      .spec.template.metadata.annotations["k8s.v1.cni.cncf.io/networks"] // ""
    ')
    rendered_sf_count=$(printf '%s' "$daemonset_json" | jq -r '
      [.spec.template.spec.containers[] | select(.name == "doca-hbn") |
        .resources.requests["nvidia.com/bf_sf"]][0] // ""
    ')
    if [[ "$rendered_networks" == "$hbn_networks" &&
      "$rendered_sf_count" == "$hbn_sf_count" ]]; then
      break
    fi
    sleep 1
  done
  [[ "${rendered_networks:-}" == "$hbn_networks" &&
    "${rendered_sf_count:-}" == "$hbn_sf_count" ]] || {
    echo "timed out waiting for the single-port HBN render" >&2
    return 1
  }

  hbn_image=$(printf '%s' "$daemonset_json" |
    jq -er '.spec.template.spec.containers[] | select(.name == "doca-hbn") | .image')
  hbn_supervisor_config=$(cat -- "$example_dir/dpu/configure-hbn-supervisor.sh")
  dpu_kube create configmap nico-local-hbn-supervisor -n "$namespace" \
    --from-literal="configure.sh=$hbn_supervisor_config" \
    --dry-run=client -o yaml | dpu_kube apply -f - >/dev/null
  cleanup_container=$(jq -cn --arg image "$hbn_image" '{
      name:"nico-local-hbn-supervisor",image:$image,
      command:["/bin/sh","-ec",
        "cp /etc/supervisor/supervisord.conf /prepared/supervisord.conf; sh /configuration/configure.sh /prepared/supervisord.conf; chroot /host /usr/bin/ovs-vsctl --if-exists del-port p1"],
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
  ')
  patch=$(jq -cn --argjson template "$template" '[{
    op:"replace",path:"/spec/template",value:$template
  }]')
  dpu_kube patch "daemonset/$daemonset" -n "$namespace" --type=json \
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

host_kube wait --for=jsonpath='{.status.phase}'=Ready \
  "dpucluster/$cluster" -n "$namespace" --timeout=15m >/dev/null
verify_runtime_cluster_artifacts

ensure_multus_crd
configure_flannel_interface
configure_virtual_network_attachments
configure_service_networks \
  app.kubernetes.io/name=nico-dhcp-server 'NICo DHCP server DaemonSet'
configure_service_networks \
  app.kubernetes.io/name=nico-fmds 'NICo FMDS DaemonSet'
configure_virtual_hardware_consumers
configure_virtual_host_interface
configure_dpu_agent_machine_identity
configure_hbn_host_namespace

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
