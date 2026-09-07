#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

source_dir=/opt/nico

case "$(uname -m)" in
  x86_64) include_x86_pxe=true ;;
  aarch64) include_x86_pxe=false ;;
  *) echo "unsupported NICo lab architecture: $(uname -m)" >&2; exit 1 ;;
esac

cloud-init status --wait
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
install -m 0755 /tmp/nico-local-first-boot \
  /usr/local/libexec/vm-first-boot
install -m 0755 /tmp/nico-local-publish-site-root \
  /usr/share/nico-local/publish-site-root.sh
install -m 0755 /tmp/nico-local-check-published-services \
  /usr/local/libexec/nico-local-check-published-services
install -m 0644 /tmp/nico-local-networks.yaml \
  /usr/share/nico-local/k8s/networks.yaml
install -m 0644 /tmp/nico-local-dhcp-relay.yaml \
  /usr/share/nico-local/k8s/dhcp-relay.yaml
install -m 0644 /tmp/nico-local-pxe-patch.json \
  /usr/share/nico-local/k8s/pxe-patch.json
install -m 0644 /tmp/nico-local-external-services.yaml \
  /usr/share/nico-local/k8s/external-services.yaml

/snap/bin/microk8s kubectl apply \
  -f /usr/share/nico-local/k8s/external-services.yaml >/dev/null
