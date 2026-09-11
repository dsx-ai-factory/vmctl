#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

serial_device=${VM_NICO_SERIAL_DEVICE:-/dev/console}

report_status() {
  status=$1
  if ! printf "%s\n" "VM-NICO-MICROK8S/1 $status" >"$serial_device"; then
    echo "warning: failed to report NICo MicroK8s $status status to $serial_device" >&2
  fi
}

report_error() {
  report_status ERROR
}

trap report_error EXIT

. /etc/vm/nico-microk8s-defaults
. /etc/vm/environment
/usr/local/libexec/vm-library-authorize-key

channel=${VM_NICO_MICROK8S_CHANNEL:-1.32/stable}
case "$channel" in
  [0-9]*.[0-9]*/stable|[0-9]*.[0-9]*/candidate|[0-9]*.[0-9]*/beta|[0-9]*.[0-9]*/edge) ;;
  *)
    echo "the NICo image's MicroK8s channel must be versioned: $channel" >&2
    exit 1
    ;;
esac

hostnamectl set-hostname nico-control-plane
modprobe br_netfilter
modprobe overlay
sysctl -p /etc/sysctl.d/99-nico-microk8s.conf >/dev/null

if ! snap list microk8s >/dev/null 2>&1; then
  snap install microk8s --classic --channel="$channel"
fi

microk8s=/snap/bin/microk8s
containerd_restart=/var/lib/vm/nico-containerd-storage-restart
/usr/local/libexec/vm-nico-configure-containerd-storage \
  /var/snap/microk8s/current/args/containerd-template.toml "$containerd_restart"
snap start microk8s
if [ -e "$containerd_restart" ]; then
  snap restart microk8s.daemon-containerd
  rm -f "$containerd_restart"
fi
timeout --foreground 900 "$microk8s" status --wait-ready

/usr/local/libexec/vm-nico-enable-addons "$microk8s" \
  dns hostpath-storage helm3 community multus registry

timeout --foreground 900 "$microk8s" kubectl wait \
  --for=condition=Ready nodes --all --timeout=900s
"$microk8s" kubectl rollout status deployment/coredns \
  -n kube-system --timeout=900s
/usr/local/libexec/vm-nico-wait-registry

usermod -a -G microk8s vm
install -d -o vm -g vm -m 0700 /home/vm/.kube
kubeconfig=$(mktemp /home/vm/.kube/.config.XXXXXX)
trap 'rm -f "$kubeconfig"; report_error' EXIT
"$microk8s" config >"$kubeconfig"
chown vm:vm "$kubeconfig"
chmod 0600 "$kubeconfig"
mv "$kubeconfig" /home/vm/.kube/config

: >/run/vm-nico-microk8s-ready
report_status READY
trap - EXIT
