#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

trap 'printf "%s\n" "VM-NICO-MICROK8S/1 ERROR" >/dev/ttyS0' EXIT

. /etc/vm/nico-microk8s-defaults
. /etc/vm/environment
/usr/local/libexec/vm-library-authorize-key

channel=${NICO_MICROK8S_CHANNEL:-1.32/stable}
case "$channel" in
  [0-9]*.[0-9]*/stable|[0-9]*.[0-9]*/candidate|[0-9]*.[0-9]*/beta|[0-9]*.[0-9]*/edge) ;;
  *)
    echo "NICO_MICROK8S_CHANNEL must be a versioned snap channel: $channel" >&2
    exit 1
    ;;
esac

modprobe br_netfilter
modprobe overlay
sysctl -p /etc/sysctl.d/99-nico-microk8s.conf >/dev/null

if ! snap list microk8s >/dev/null 2>&1; then
  snap install microk8s --classic --channel="$channel"
fi

microk8s=/snap/bin/microk8s
snap start microk8s
timeout --foreground 900 "$microk8s" status --wait-ready

for addon in dns hostpath-storage helm3 community multus; do
  "$microk8s" enable "$addon"
done

timeout --foreground 900 "$microk8s" kubectl wait \
  --for=condition=Ready nodes --all --timeout=900s
"$microk8s" kubectl rollout status deployment/coredns \
  -n kube-system --timeout=900s

# Derived images can stage the build-time certificate fingerprints before
# publication. On their first runtime boot, rotate only those staged
# certificates after the final network identity exists. This is a no-op for
# the reusable parent and on every ordinary restart.
/usr/local/libexec/vm-nico-refresh-certificates

usermod -a -G microk8s vm
install -d -o vm -g vm -m 0700 /home/vm/.kube
kubeconfig=$(mktemp /home/vm/.kube/.config.XXXXXX)
trap 'rm -f "$kubeconfig"; printf "%s\n" "VM-NICO-MICROK8S/1 ERROR" >/dev/ttyS0' EXIT
"$microk8s" config >"$kubeconfig"
chown vm:vm "$kubeconfig"
chmod 0600 "$kubeconfig"
mv "$kubeconfig" /home/vm/.kube/config

: >/run/vm-nico-microk8s-ready
printf "%s\n" "VM-NICO-MICROK8S/1 READY" >/dev/ttyS0
trap - EXIT
