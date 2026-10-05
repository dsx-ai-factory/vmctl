#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

record_build_failure() {
  result=$?
  trap - EXIT
  if [[ $result != 0 ]]; then
    if ! KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
        sh "${VM_NICO_NETWORK_DIAGNOSTICS_COMMAND:-/usr/local/libexec/vm-nico-record-network-state}"; then
      echo 'warning: NICo network snapshot is incomplete; preserving lab build failure' >&2
    fi
  fi
  exit "$result"
}
trap record_build_failure EXIT

source_dir=/opt/nico
provisioning_mode_file=/usr/share/nico/provisioning-mode

case "$(uname -m)" in
  x86_64) include_x86_pxe=true ;;
  aarch64) include_x86_pxe=false ;;
  *) echo "unsupported NICo lab architecture: $(uname -m)" >&2; exit 1 ;;
esac

cloud-init status --wait
bash /tmp/nico-local-enable-kine-debug
provisioning_mode=$(cat "$provisioning_mode_file")
case "$provisioning_mode" in
  dpf|pxe) ;;
  *) echo "NICo image provisioning mode must be dpf or pxe" >&2; exit 1 ;;
esac
/snap/bin/microk8s status --wait-ready
/snap/bin/microk8s kubectl rollout status \
  deployment/nico-api -n nico-system --timeout=15m
/snap/bin/microk8s kubectl rollout status \
  deployment/nico-rest-api -n nico-rest --timeout=15m
test -d "$source_dir/pxe"
test -s /usr/share/nico/forge-scout
if [[ "$include_x86_pxe" == true ]]; then
  for artifact in ipxe.efi scout.efi scout.squashfs; do
    test -s "/usr/share/nico/boot-artifacts/x86_64/$artifact"
  done
else
  test ! -e /usr/share/nico/boot-artifacts/x86_64
fi

install -d -m 0755 /usr/local/libexec/nico-bmc-mock
install -m 0755 /tmp/nico-bmc-mock-build \
  /usr/local/libexec/nico-bmc-mock/build.sh
install -m 0644 /tmp/nico-bmc-mock-source.env \
  /usr/local/libexec/nico-bmc-mock/source.env
install -m 0755 /tmp/nico-bmc-mock-image-reference \
  /usr/local/libexec/nico-bmc-mock/image-reference.sh
install -m 0644 /tmp/nico-bmc-mock-configurable-dpu-firmware.patch \
  /usr/local/libexec/nico-bmc-mock/configurable-dpu-firmware.patch
install -m 0644 /tmp/nico-bmc-mock-persistent-libvirt-boot-order.patch \
  /usr/local/libexec/nico-bmc-mock/persistent-libvirt-boot-order.patch
install -m 0644 /tmp/nico-bmc-mock-once-libvirt-boot-override.patch \
  /usr/local/libexec/nico-bmc-mock/once-libvirt-boot-override.patch
install -m 0644 /tmp/nico-bmc-mock-dpu-config-media.patch \
  /usr/local/libexec/nico-bmc-mock/dpu-config-media.patch
install -m 0644 /tmp/nico-bmc-mock-boot-once-virtual-media.patch \
  /usr/local/libexec/nico-bmc-mock/boot-once-virtual-media.patch
install -m 0644 /tmp/nico-bmc-mock-hpe-warm-reset.patch \
  /usr/local/libexec/nico-bmc-mock/hpe-warm-reset.patch
bmc_image=$(
  /usr/local/libexec/nico-bmc-mock/image-reference.sh localhost:32000/nico
)
/usr/local/libexec/nico-bmc-mock/build.sh "$bmc_image"
docker system prune --all --force --volumes
sync
fstrim --all --verbose

apt-get update
if [[ $(uname -m) != aarch64 ]]; then
  DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    qemu-user-binfmt
  systemctl restart systemd-binfmt.service
  test -r /proc/sys/fs/binfmt_misc/qemu-aarch64
  grep -Fqx enabled /proc/sys/fs/binfmt_misc/qemu-aarch64
fi
rm -rf /var/lib/apt/lists/*

install -d -m 0755 \
  /usr/share/nico-local/boot-artifacts \
  /usr/share/nico-local/k8s \
  /usr/share/nico-local/source \
  /usr/local/libexec
install -m 0755 /tmp/nico-local-build-pxe-artifacts \
  /usr/local/libexec/nico-local-build-pxe-artifacts
install -m 0755 /tmp/nico-local-publish-dpu-image \
  /usr/local/libexec/nico-local-publish-dpu-image
install -m 0644 /tmp/nico-local-pxe-dhcp.network \
  /usr/share/nico-local/boot-artifacts/dhcp.network
install -m 0644 /tmp/nico-local-scout-dhcp.network \
  /usr/share/nico-local/boot-artifacts/scout-dhcp.network
install -m 0755 /tmp/nico-local-scout-loader-postinst \
  /usr/share/nico-local/boot-artifacts/scout-loader-postinst.chroot
install -m 0755 /tmp/nico-local-scout-postinst \
  /usr/share/nico-local/boot-artifacts/scout-postinst.chroot
install -m 0755 /tmp/nico-local-scout-pre \
  /usr/share/nico-local/boot-artifacts/scout-pre.sh
install -m 0755 /tmp/nico-local-pxe-disk-imaging \
  /usr/share/nico-local/boot-artifacts/disk-imaging.sh
install -m 0755 /tmp/nico-local-pxe-host-disk-imaging \
  /usr/share/nico-local/boot-artifacts/host-disk-imaging.sh
if [[ "$provisioning_mode" == dpf ]]; then
  test -s /tmp/nico-local-firmware-installer
  install -m 0755 /tmp/nico-local-firmware-installer \
    /usr/share/nico-local/boot-artifacts/firmware-installer
  test -s /tmp/nico-local-installer-media
  install -m 0755 /tmp/nico-local-installer-media \
    /usr/local/libexec/nico-local-installer-media
  test -s /tmp/nico-local-host-firmware-installer
  install -m 0755 /tmp/nico-local-host-firmware-installer \
    /usr/share/nico-local/boot-artifacts/host-firmware-installer
fi
if [[ "$include_x86_pxe" == true ]]; then
  install -d -m 0755 /usr/share/nico-local/boot-artifacts/x86_64
  for artifact in ipxe.efi scout.efi scout.squashfs; do
    install -m 0644 "/usr/share/nico/boot-artifacts/x86_64/$artifact" \
      "/usr/share/nico-local/boot-artifacts/x86_64/$artifact"
  done
fi
go build -trimpath -o /usr/share/nico-local/boot-artifacts/nico-local-tftpd \
  /tmp/nico-local-tftpd.go
go build -trimpath -o /usr/local/libexec/nico-local-oci-append \
  /tmp/nico-local-oci-append.go
cp -a "$source_dir/pxe" /usr/share/nico-local/source/pxe
install -m 0755 /tmp/nico-local-attach \
  /usr/share/nico-local/attach-nico.sh
install -m 0755 /tmp/nico-local-render-template \
  /usr/local/libexec/nico-local-render-template
install -m 0755 /tmp/nico-local-detach \
  /usr/share/nico-local/detach-nico.sh
install -m 0755 /tmp/nico-local-seed-credentials \
  /usr/share/nico-local/seed-credentials.sh
install -m 0755 /tmp/nico-local-provision-lab \
  /usr/share/nico-local/provision-lab.sh
install -m 0755 /tmp/vm-nico-restore-ready /usr/local/libexec/vm-nico-restore-ready
install -m 0644 /tmp/vm-nico-restore-ready.service /etc/systemd/system/vm-nico-restore-ready.service
systemctl enable vm-nico-restore-ready.service

install -m 0755 /tmp/nico-local-first-boot \
  /usr/local/libexec/vm-first-boot
install -m 0755 /tmp/nico-local-image-topology \
  /usr/local/libexec/nico-local-image-topology
install -m 0755 /tmp/nico-local-configure-dpf-endpoints \
  /usr/local/libexec/nico-local-configure-dpf-endpoints
install -m 0755 /tmp/nico-local-publish-site-root \
  /usr/share/nico-local/publish-site-root.sh
install -m 0755 /tmp/nico-local-configure-host-os \
  /usr/local/libexec/nico-local-configure-host-os
install -m 0755 /tmp/nico-local-record-registration-state \
  /usr/local/libexec/nico-local-record-registration-state
install -m 0755 /tmp/nico-local-start-site-agent \
  /usr/local/libexec/nico-local-start-site-agent
install -m 0755 /tmp/nico-local-configure-dpf-bfb \
  /usr/local/libexec/nico-local-configure-dpf-bfb
if [[ "$provisioning_mode" == dpf ]]; then
  install -m 0755 /tmp/nico-local-dpu-kubectl \
    /usr/local/libexec/nico-local-dpu-kubectl
  install -m 0755 /tmp/nico-local-bmc-proxy \
    /usr/local/libexec/nico-local-bmc-proxy
  install -m 0755 /tmp/nico-local-dhcp-relay \
    /usr/local/libexec/nico-local-dhcp-relay
  install -m 0755 /tmp/nico-local-registry-proxy \
    /usr/local/libexec/nico-local-registry-proxy
  install -m 0755 /tmp/nico-local-enable-dpf-compatibility \
    /usr/local/libexec/nico-local-enable-dpf-compatibility
  install -m 0644 /tmp/nico-local-dpf-compatibility.service \
    /etc/systemd/system/nico-local-dpf-compatibility.service
  install -m 0644 /tmp/nico-local-dpf-registry-proxy.service \
    /etc/systemd/system/nico-local-dpf-registry-proxy.service
  install -m 0644 /tmp/nico-local-dpf-redfish-proxy@.service \
    /etc/systemd/system/nico-local-dpf-redfish-proxy@.service
  systemctl daemon-reload
  chmod 0755 /tmp/nico-local-configure-static-dpf
  /tmp/nico-local-configure-static-dpf --image-build
fi
install -m 0755 /tmp/nico-local-check-published-services \
  /usr/local/libexec/nico-local-check-published-services
install -m 0644 /tmp/nico-local-networks.yaml \
  /usr/share/nico-local/k8s/networks.yaml
dhcp_relay_manifest=/tmp/nico-local-dhcp-relay.yaml
if [[ "$provisioning_mode" == dpf ]]; then
  dhcp_relay_manifest=/tmp/nico-local-dhcp-relay-dpf.yaml
fi
install -m 0644 "$dhcp_relay_manifest" \
  /usr/share/nico-local/k8s/dhcp-relay.yaml
pxe_patch=/tmp/nico-local-pxe-patch.json
if [[ "$provisioning_mode" == dpf ]]; then
  pxe_patch=/tmp/nico-local-pxe-dpf-patch.json
fi
install -m 0644 "$pxe_patch" \
  /usr/share/nico-local/k8s/pxe-patch.json
install -m 0644 /tmp/nico-local-external-services.yaml \
  /usr/share/nico-local/k8s/external-services.yaml
install -m 0644 /tmp/nico-local-dpf-bfb-registry-service.yaml \
  /usr/share/nico-local/k8s/dpf-bfb-registry-service.yaml

/snap/bin/microk8s kubectl apply \
  -f /usr/share/nico-local/k8s/external-services.yaml >/dev/null

rm -f \
  /tmp/nico-local-enable-kine-debug \
  /tmp/nico-local-start-site-agent \
  /tmp/nico-local-bmc-proxy \
  /tmp/nico-local-configure-dpf-bfb \
  /tmp/nico-local-configure-host-os \
  /tmp/nico-local-dhcp-relay \
  /tmp/nico-local-dhcp-relay-dpf.yaml \
  /tmp/nico-local-configure-static-dpf \
  /tmp/nico-local-dpf-compatibility.service \
  /tmp/nico-local-dpu-kubectl \
  /tmp/nico-local-dpf-bfb-registry-service.yaml \
  /tmp/nico-local-enable-dpf-compatibility \
  /tmp/nico-local-dpf-redfish-proxy@.service \
  /tmp/nico-local-dpf-registry-proxy.service \
  /tmp/nico-local-firmware-installer \
  /tmp/nico-local-installer-media \
  /tmp/nico-local-host-firmware-installer \
  /tmp/nico-local-registry-proxy \
  /tmp/nico-local-pxe-dpf-patch.json
