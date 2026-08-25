#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

if [[ $EUID -ne 0 ]]; then
  echo "run this script with sudo" >&2
  exit 1
fi

cni_root=/var/snap/microk8s/current/args/cni-network
apiserver_args=/var/snap/microk8s/current/args/kube-apiserver
service_ip='10.152.183.1'
loopback_api='https://127.0.0.1:16443'
multus_binary=/var/snap/microk8s/current/opt/cni/bin/multus
kubelite_service=snap.microk8s.daemon-kubelite.service
containerd_service=snap.microk8s.daemon-containerd.service
namespace=kube-system
daemonset=kube-multus-ds

[[ -d $cni_root ]] || {
  echo "MicroK8s CNI configuration is missing: $cni_root" >&2
  exit 1
}

service_cidr=$(
  sed -n -E \
    's/^--service-cluster-ip-range[=[:space:]]+([^,[:space:]]+).*$/\1/p' \
    "$apiserver_args" \
    | head -n 1
)
[[ $service_cidr =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+/[0-9]+$ ]] || {
  echo "Could not determine the IPv4 Service CIDR from $apiserver_args" >&2
  exit 1
}

# GlobalProtect routes otherwise send the Kubernetes Service CIDR through
# gpd0 before kube-proxy can translate local service addresses.
ip -4 route replace "$service_cidr" dev lo proto static
echo "routed Kubernetes Service CIDR $service_cidr through loopback"

# Calico's install-cni init container regenerates calico-kubeconfig whenever
# calico-node is recreated. Pin both the generator and the host-networked node
# agent to the loopback API so a later rollout cannot restore the VPN-colliding
# service address.
for calico_container in install-cni calico-node; do
  microk8s kubectl -n kube-system set env daemonset/calico-node \
    KUBERNETES_SERVICE_HOST=127.0.0.1 \
    KUBERNETES_SERVICE_PORT=16443 \
    KUBERNETES_SERVICE_PORT_HTTPS=16443 \
    --containers="$calico_container" >/dev/null
done
echo "pinned Calico's generated API configuration to $loopback_api"

microk8s kubectl -n "$namespace" set env daemonset/kube-multus-ds \
  KUBERNETES_SERVICE_HOST=127.0.0.1 \
  KUBERNETES_SERVICE_PORT=16443 \
  KUBERNETES_SERVICE_PORT_HTTPS=16443 \
  --containers=kube-multus >/dev/null
microk8s kubectl -n "$namespace" patch daemonset kube-multus-ds \
  --type=json \
  -p='[{"op":"replace","path":"/spec/template/spec/initContainers/0/command","value":["/usr/bin/sh","-ec","cp /usr/src/multus-cni/bin/multus /host/opt/cni/bin/.multus.rms-local-new && mv -f /host/opt/cni/bin/.multus.rms-local-new /host/opt/cni/bin/multus"]}]' \
  >/dev/null
echo "pinned Multus to $loopback_api with atomic binary installation"

mapfile -d '' cni_kubeconfigs < <(
  grep -RIlZ \
    --exclude='*.rms-local-backup' \
    -- "$service_ip" "$cni_root" 2>/dev/null || true
)

if ((${#cni_kubeconfigs[@]} > 0)); then
  for kubeconfig in "${cni_kubeconfigs[@]}"; do
    backup=${kubeconfig}.rms-local-backup
    if [[ ! -e $backup ]]; then
      cp -a -- "$kubeconfig" "$backup"
    fi
    sed -i \
      -e "s#https://\[${service_ip//./\.}\]:443#${loopback_api}#g" \
      -e "s#https://${service_ip//./\.}:443#${loopback_api}#g" \
      "$kubeconfig"
    echo "updated $kubeconfig (backup: $backup)"
  done
elif ! grep -RIlq \
  --exclude='*.rms-local-backup' \
  -- "$loopback_api" "$cni_root" 2>/dev/null; then
  echo "No CNI kubeconfig contains either the service or loopback API address" >&2
  exit 1
else
  echo "CNI kubeconfigs already use $loopback_api"
fi

services_stopped=false
ensure_services_started() {
  if [[ $services_stopped == true ]]; then
    systemctl start "$containerd_service" || true
    systemctl start "$kubelite_service" || true
  fi
}
trap ensure_services_started EXIT

systemctl stop "$kubelite_service"
services_stopped=true

# Stop only the short-lived CNI executables. With kubelite stopped, containerd
# cannot enqueue replacements while these blocked calls drain.
mapfile -t cni_pids < <(
  for process_name in multus calico calico-ipam; do
    pgrep -x "$process_name" || true
  done
)
if ((${#cni_pids[@]} > 0)); then
  kill -TERM "${cni_pids[@]}"
fi

for _ in {1..10}; do
  if ! pgrep -x multus >/dev/null \
    && ! pgrep -x calico >/dev/null \
    && ! pgrep -x calico-ipam >/dev/null; then
    break
  fi
  sleep 1
done

mapfile -t cni_pids < <(
  for process_name in multus calico calico-ipam; do
    pgrep -x "$process_name" || true
  done
)
if ((${#cni_pids[@]} > 0)); then
  kill -KILL "${cni_pids[@]}"
fi

[[ -x $multus_binary ]] || {
  echo "Multus CNI binary is missing or not executable: $multus_binary" >&2
  exit 1
}
echo "preserving the atomically managed Multus binary"

systemctl restart "$containerd_service"
systemctl start "$kubelite_service"

for _ in {1..60}; do
  if microk8s kubectl get --raw=/readyz >/dev/null 2>&1; then
    break
  fi
  sleep 2
done
microk8s kubectl get --raw=/readyz >/dev/null

microk8s kubectl -n "$namespace" rollout status \
  "daemonset/$daemonset" \
  --timeout=300s

[[ -x $multus_binary ]] || {
  echo "Multus did not reinstall $multus_binary" >&2
  exit 1
}

microk8s kubectl wait node --all \
  --for=condition=Ready \
  --timeout=300s

services_stopped=false
trap - EXIT
echo "MicroK8s CNI recovered with its API client pinned to $loopback_api"
