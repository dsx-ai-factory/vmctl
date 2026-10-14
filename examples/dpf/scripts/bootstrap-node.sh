#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
source /usr/share/dpf/versions.env
role=$1 address=$2 name=$3
hostnamectl set-hostname "$name"
getent hosts "$name" >/dev/null || printf '127.0.1.1 %s\n' "$name" >>/etc/hosts
swapoff -a
modprobe overlay
modprobe br_netfilter
sysctl --system >/dev/null
printf 'KUBELET_EXTRA_ARGS="--node-ip=%s"\n' "$address" >/etc/default/kubelet
systemctl daemon-reload
systemctl restart containerd kubelet
if [[ $role == host ]]; then exit 0; fi
case "$role" in
  management) pods=10.240.0.0/16; services=10.97.0.0/16 ;;
  control-plane) pods=10.244.0.0/16; services=10.96.0.0/16 ;;
  *) echo 'Invalid control-plane role' >&2; exit 1 ;;
esac
if [[ ! -f /etc/kubernetes/admin.conf ]]; then
  kubeadm init --kubernetes-version="$KUBERNETES_VERSION" --apiserver-advertise-address="$address" --pod-network-cidr="$pods" --service-cidr="$services" --node-name="$name" --skip-token-print
fi
if [[ $role == management ]]; then
  curl -fL --retry 3 "https://raw.githubusercontent.com/flannel-io/flannel/$FLANNEL_VERSION/Documentation/kube-flannel.yml" -o /tmp/dpf-flannel.yaml
  python3 - <<'PY'
import yaml,subprocess,json
interfaces=json.loads(subprocess.check_output(['ip','-j','address']))
interface=next(i['ifname'] for i in interfaces if any(a.get('local')=='192.168.50.10' for a in i['addr_info']))
p='/tmp/dpf-flannel.yaml'
objects=list(yaml.safe_load_all(open(p).read().replace('10.244.0.0/16','10.240.0.0/16')))
for o in objects:
    if o and o['kind']=='DaemonSet':
        for c in o['spec']['template']['spec']['containers']:
            if c['name']=='kube-flannel':c['args'].append('--iface='+interface)
with open(p,'w') as f:yaml.safe_dump_all(objects,f)
PY
  kubectl --kubeconfig=/etc/kubernetes/admin.conf apply -f /tmp/dpf-flannel.yaml
  kubectl --kubeconfig=/etc/kubernetes/admin.conf taint nodes "$name" node-role.kubernetes.io/control-plane:NoSchedule- --overwrite
else
  # Static control plane is external to the DPU worker inventory.
  cat >/var/lib/kubelet/external-control-plane.yaml <<'YAML'
apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
address: 127.0.0.1
readOnlyPort: 0
authentication:
  anonymous:
    enabled: false
  webhook:
    enabled: false
authorization:
  mode: AlwaysAllow
staticPodPath: /etc/kubernetes/manifests
cgroupDriver: systemd
containerRuntimeEndpoint: unix:///run/containerd/containerd.sock
failSwapOn: true
YAML
  install -d /etc/systemd/system/kubelet.service.d
  cat >/etc/systemd/system/kubelet.service.d/20-external-control-plane.conf <<'UNIT'
[Service]
ExecStart=
ExecStart=/usr/local/bin/kubelet --config=/var/lib/kubelet/external-control-plane.yaml
UNIT
  systemctl daemon-reload
  systemctl restart kubelet
  kubectl --kubeconfig=/etc/kubernetes/admin.conf delete node "$name" --ignore-not-found
fi
