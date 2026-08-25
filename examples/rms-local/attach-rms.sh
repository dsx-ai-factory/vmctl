#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
KUBECTL_BIN=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
KUBECONFIG=${KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}

kube() {
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" "$@"
}

network_status_ok() {
  pod=$1
  kube -n lab-system get pod "$pod" \
    -o jsonpath='{.metadata.annotations.k8s\.v1\.cni\.cncf\.io/network-status}' 2>/dev/null |
    jq -e '
      any(.[]; .interface == "bmc" and any(.ips[]?; . == "10.90.1.200")) and
      any(.[]; .interface == "nvos" and any(.ips[]?; . == "10.90.2.200"))
    ' >/dev/null 2>&1
}

direct_pod=rms-api-server-rms-local

kube get crd network-attachment-definitions.k8s.cni.cncf.io >/dev/null 2>&1 || {
  echo "Multus is not enabled; run 'sudo microk8s enable multus' and retry" >&2
  exit 1
}
ip link show rms-vm-bmc >/dev/null 2>&1 || {
  echo "host bridge rms-vm-bmc is missing; run ./export-networks.sh first" >&2
  exit 1
}
ip link show rms-vm-nvos >/dev/null 2>&1 || {
  echo "host bridge rms-vm-nvos is missing; run ./export-networks.sh first" >&2
  exit 1
}

kube apply -f "$example_dir/k8s/networks.yaml"
attachments='[{"name":"rms-local-bmc","interface":"bmc","ips":["10.90.1.200/24"]},{"name":"rms-local-nvos","interface":"nvos","ips":["10.90.2.200/24"]}]'
patch=$(jq -nc --arg attachments "$attachments" '
  {spec:{strategy:{type:"Recreate",rollingUpdate:null},template:{metadata:{annotations:{"k8s.v1.cni.cncf.io/networks":$attachments}},spec:{hostNetwork:false,dnsPolicy:"ClusterFirst"}}}}
')
kube -n lab-system patch deployment rms-api-server --type=merge --patch "$patch" >/dev/null

# A healthy MicroK8s normally creates the Deployment Pod. Some long-lived local
# clusters can have healthy API/kubelet processes while the Deployment controller
# or scheduler caches remain stalled. Reuse a healthy fallback Pod when present,
# otherwise allow the managed path a short reconciliation window before binding a
# Pod directly to the single local node. Helm still owns its ConfigMap and Service.
if kube -n lab-system get pod "$direct_pod" >/dev/null 2>&1 &&
   [ "$(kube -n lab-system get pod "$direct_pod" -o jsonpath='{.status.phase}')" = Running ] &&
   network_status_ok "$direct_pod"; then
  kube -n lab-system patch deployment rms-api-server --type=merge \
    --patch '{"spec":{"replicas":0}}' >/dev/null
  pod=$direct_pod
else
  pod=
  attempts=3
  attempt=0
  while [ "$attempt" -lt "$attempts" ]; do
    pod=$(kube -n lab-system get pods -l app=rms-api-server \
      --field-selector=status.phase=Running --sort-by=.metadata.creationTimestamp \
      -o name | tail -n 1)
    pod=${pod#pod/}
    [ -n "$pod" ] && break
    attempt=$((attempt + 1))
    sleep 1
  done

  if [ -z "$pod" ]; then
    echo "RMS Deployment did not produce a running Pod; using the single-node lab fallback" >&2
    node=$(kube get nodes -o jsonpath='{.items[0].metadata.name}')
    [ -n "$node" ] || {
      echo "no Kubernetes node was found" >&2
      exit 1
    }
    kube -n lab-system create serviceaccount default --dry-run=client -o yaml |
      kube apply -f -
    kube -n lab-system delete pod "$direct_pod" --ignore-not-found --wait=true
    kube -n lab-system get deployment rms-api-server -o json |
      jq --arg name "$direct_pod" --arg node "$node" '
        {
          apiVersion: "v1",
          kind: "Pod",
          metadata: {
            name: $name,
            namespace: .metadata.namespace,
            labels: .spec.template.metadata.labels,
            annotations: (
              .spec.template.metadata.annotations +
              {"rms-local.vmctl.io/workload-mode": "direct-node-fallback"}
            )
          },
          spec: (
            .spec.template.spec +
            {nodeName: $node, automountServiceAccountToken: false}
          )
        }
      ' | kube create -f -
    kube -n lab-system patch deployment rms-api-server --type=merge \
      --patch '{"spec":{"replicas":0}}' >/dev/null
    kube -n lab-system wait --for=condition=Ready "pod/$direct_pod" --timeout=10m
    pod=$direct_pod
  fi
fi

[ -n "$pod" ] || {
  echo "no running RMS API server Pod was found" >&2
  exit 1
}
network_status_ok "$pod"
echo "RMS is attached directly to the simulated BMC and NVOS management networks"
