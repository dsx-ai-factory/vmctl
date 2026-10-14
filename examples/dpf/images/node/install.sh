#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
source /tmp/dpf-versions.env
DPF_ROLE=$(cat /tmp/dpf-role)
export DEBIAN_FRONTEND=noninteractive
cloud-init status --wait
apt-get update
apt-get install -y --no-install-recommends ca-certificates curl jq python3 python3-yaml iproute2 iputils-ping ethtool tcpdump iperf3 openssl
install -D -m 0644 /tmp/dpf-versions.env /usr/share/dpf/versions.env
printf '%s\n' "$DPF_ROLE" >/usr/share/dpf/role
case "$DPF_ROLE" in
  management|control-plane|host)
    apt-get install -y --no-install-recommends containerd containernetworking-plugins conntrack socat iptables
    install -d /etc/containerd /opt/cni/bin /etc/kubernetes /var/lib/kubelet
    containerd config default >/etc/containerd/config.toml
    sed -i 's/SystemdCgroup = false/SystemdCgroup = true/g' /etc/containerd/config.toml
    cp -a /usr/lib/cni/. /opt/cni/bin/
    for binary in kubeadm kubelet kubectl; do
      curl --fail --location --retry 3 "https://dl.k8s.io/release/$KUBERNETES_VERSION/bin/linux/arm64/$binary" -o "/tmp/$binary"
      curl --fail --location --retry 3 "https://dl.k8s.io/release/$KUBERNETES_VERSION/bin/linux/arm64/$binary.sha256" -o "/tmp/$binary.sha256"
      printf '%s  %s\n' "$(cat "/tmp/$binary.sha256")" "/tmp/$binary" | sha256sum --check
      install -m 0755 "/tmp/$binary" "/usr/local/bin/$binary"
    done
    cat >/etc/modules-load.d/dpf.conf <<'MODULES'
overlay
br_netfilter
MODULES
    cat >/etc/sysctl.d/90-dpf.conf <<'SYSCTL'
net.ipv4.ip_forward=1
net.bridge.bridge-nf-call-iptables=1
net.bridge.bridge-nf-call-ip6tables=1
SYSCTL
    cat >/etc/systemd/system/kubelet.service <<'UNIT'
[Unit]
Description=Kubernetes kubelet
After=network-online.target containerd.service
Wants=network-online.target
[Service]
Environment="KUBELET_KUBECONFIG_ARGS=--bootstrap-kubeconfig=/etc/kubernetes/bootstrap-kubelet.conf --kubeconfig=/etc/kubernetes/kubelet.conf"
Environment="KUBELET_CONFIG_ARGS=--config=/var/lib/kubelet/config.yaml"
EnvironmentFile=-/var/lib/kubelet/kubeadm-flags.env
EnvironmentFile=-/etc/default/kubelet
ExecStart=/usr/local/bin/kubelet $KUBELET_KUBECONFIG_ARGS $KUBELET_CONFIG_ARGS $KUBELET_KUBEADM_ARGS $KUBELET_EXTRA_ARGS
Restart=always
RestartSec=10
[Install]
WantedBy=multi-user.target
UNIT
    systemctl enable containerd kubelet
    ;;
  infrastructure)
    apt-get install -y --no-install-recommends dnsmasq-base iptables podman socat
    # The shared Redfish proxy resolves BMC neighbors on this interface.
    install -d /etc/systemd/network
    cat >/etc/systemd/network/10-dpf-admin.link <<'LINK'
[Match]
MACAddress=02:dd:50:00:00:fa
[Link]
NamePolicy=
Name=nico-vm-oob
LINK
    ;;
  probe) ;;
  *) printf 'Unsupported DPF role: %s\n' "$DPF_ROLE" >&2; exit 1 ;;
esac
if [[ $DPF_ROLE == management ]]; then
  curl -fL --retry 3 "https://get.helm.sh/helm-$HELM_VERSION-linux-arm64.tar.gz" -o /tmp/helm.tar.gz
  curl -fL --retry 3 "https://get.helm.sh/helm-$HELM_VERSION-linux-arm64.tar.gz.sha256sum" -o /tmp/helm.sha256
  printf '%s  /tmp/helm.tar.gz\n' "$(awk '{print $1}' /tmp/helm.sha256)" | sha256sum --check
  tar -xzf /tmp/helm.tar.gz -C /tmp
  install -m 0755 /tmp/linux-arm64/helm /usr/local/bin/helm
fi
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
