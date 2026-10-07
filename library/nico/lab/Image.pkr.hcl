# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

packer {
  required_version = ">= 1.14.0"
  required_plugins {
    qemu = {
      version = "= 1.1.5"
      source  = "github.com/hashicorp/qemu"
    }
  }
}

locals {
  control_plane_is_aarch64 = var.nico_control_plane_arch == "aarch64"
  vm_from                  = local.control_plane_is_aarch64 ? "library/nico-${var.nico_control_plane_contract}-arm64:latest" : "library/nico-${var.nico_control_plane_contract}-amd64:latest"
}

variable "nico_control_plane_arch" {
  type    = string
  default = "x86_64"
  validation {
    condition     = contains(["x86_64", "aarch64"], var.nico_control_plane_arch)
    error_message = "NICo control-plane architecture must be x86_64 or aarch64."
  }
}

variable "nico_control_plane_contract" {
  type    = string
  default = "pxe"
  validation {
    condition     = contains(["dpf", "pxe"], var.nico_control_plane_contract)
    error_message = "NICo control-plane contract must be dpf or pxe."
  }
}

variable "nico_build_memory_mib" {
  type    = number
  default = 16384
}

variable "nico_build_cpus" {
  type    = number
  default = 8
}

variable "nico_local_bmc_proxy_binary" {
  type    = string
  default = "/dev/null"
}

variable "nico_local_dhcp_relay_binary" {
  type    = string
  default = "/dev/null"
}

variable "nico_local_registry_proxy_binary" {
  type    = string
  default = "/dev/null"
}

variable "nico_local_firmware_installer_binary" {
  type    = string
  default = "/dev/null"
}

variable "nico_local_installer_media_binary" {
  type    = string
  default = "/dev/null"
}

variable "nico_local_host_firmware_installer_binary" {
  type    = string
  default = "/dev/null"
}

variable "nico_local_dpu_image" {
  type    = string
  default = "/dev/null"
}

variable "nico_local_host_image" {
  type    = string
  default = "/dev/null"
}

variable "nico_local_native_doca_spec" {
  type    = string
  # Non-DPF lab consumers do not configure a DPU flavor. DPF builds require it.
  default = "/dev/null"
}

variable "nico_local_ovs_cni_artifacts" {
  type    = string
  default = ""
}

variable "nico_local_topology" {
  type    = string
  default = "/dev/null"
}

variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}

variable "vm_parent_url" { type = string }
variable "vm_parent_checksum" { type = string }
variable "vm_parent_virtual_size_bytes" { type = string }

source "qemu" "nico_lab" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  qemu_binary          = local.control_plane_is_aarch64 ? "qemu-system-aarch64" : "qemu-system-x86_64"
  accelerator          = "kvm"
  machine_type         = local.control_plane_is_aarch64 ? "virt" : "q35"
  cpu_model            = "host"
  efi_boot             = local.control_plane_is_aarch64
  efi_firmware_code    = local.control_plane_is_aarch64 ? "/usr/share/AAVMF/AAVMF_CODE.fd" : null
  efi_firmware_vars    = local.control_plane_is_aarch64 ? "/usr/share/AAVMF/AAVMF_VARS.fd" : null
  efi_drop_efivars     = local.control_plane_is_aarch64
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_discard         = "unmap"
  disk_detect_zeroes   = "unmap"
  disk_size            = "220G"
  output_directory     = "output/nico-lab"
  vm_name              = "nico-lab.qcow2"
  memory               = var.nico_build_memory_mib
  cpus                 = var.nico_build_cpus
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "45m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-library-nico-lab-build\nlocal-hostname: nico-control-plane\n"
    "user-data" = <<-CLOUD
      #cloud-config
      users:
        - name: vm
          groups: [adm, sudo]
          shell: /bin/bash
          sudo: ALL=(ALL) NOPASSWD:ALL
          ssh_authorized_keys:
            - ${var.vm_ssh_authorized_key}
      write_files:
        - path: /etc/vm/environment
          owner: root:root
          permissions: '0600'
          content: |
            NICO_CONFIGURE_RUNTIME=false
            NICO_LOCAL_HOST_ARCH=${var.nico_control_plane_arch}
            NICO_DPF_HELM_REPOSITORY=oci://192.168.49.250:32443/nico
      disable_root: true
      ssh_pwauth: false
    CLOUD
  }
}

build {
  sources = ["source.qemu.nico_lab"]

  provisioner "file" {
    source      = var.nico_local_topology
    destination = "/tmp/nico-local-topology.json"
  }

  provisioner "file" {
    source      = "image-topology.py"
    destination = "/tmp/nico-local-image-topology"
  }

  provisioner "file" {
    source      = "configure-dpf-endpoints.sh"
    destination = "/tmp/nico-local-configure-dpf-endpoints"
  }

  provisioner "file" {
    source      = "build-pxe-artifacts.sh"
    destination = "/tmp/nico-local-build-pxe-artifacts"
  }

  provisioner "file" {
    source      = "publish-dpu-image.sh"
    destination = "/tmp/nico-local-publish-dpu-image"
  }

  provisioner "file" {
    source      = "boot-artifacts/dhcp.network"
    destination = "/tmp/nico-local-pxe-dhcp.network"
  }

  provisioner "file" {
    source      = "boot-artifacts/scout-dhcp.network"
    destination = "/tmp/nico-local-scout-dhcp.network"
  }

  provisioner "file" {
    source      = "boot-artifacts/scout-loader-postinst.chroot"
    destination = "/tmp/nico-local-scout-loader-postinst"
  }

  provisioner "file" {
    source      = "boot-artifacts/scout-postinst.chroot"
    destination = "/tmp/nico-local-scout-postinst"
  }

  provisioner "file" {
    source      = "boot-artifacts/scout-pre.sh"
    destination = "/tmp/nico-local-scout-pre"
  }

  provisioner "file" {
    source      = "boot-artifacts/disk-imaging.sh"
    destination = "/tmp/nico-local-pxe-disk-imaging"
  }

  provisioner "file" {
    source      = "boot-artifacts/host-disk-imaging.sh"
    destination = "/tmp/nico-local-pxe-host-disk-imaging"
  }

  provisioner "file" {
    source      = "cmd/nico-local-tftpd/main.go"
    destination = "/tmp/nico-local-tftpd.go"
  }

  provisioner "file" {
    source      = "cmd/nico-local-oci-append/main.go"
    destination = "/tmp/nico-local-oci-append.go"
  }

  provisioner "file" {
    source      = "attach-nico.sh"
    destination = "/tmp/nico-local-attach"
  }

  provisioner "file" {
    source      = "render-template.py"
    destination = "/tmp/nico-local-render-template"
  }

  provisioner "file" {
    source      = "detach-nico.sh"
    destination = "/tmp/nico-local-detach"
  }

  provisioner "file" {
    source      = "seed-credentials.sh"
    destination = "/tmp/nico-local-seed-credentials"
  }

  provisioner "file" {
    source      = "provision-lab.sh"
    destination = "/tmp/nico-local-provision-lab"
  }

  provisioner "file" {
    source      = var.nico_local_native_doca_spec
    destination = "/tmp/nico-local-native-doca-spec.json"
  }

  provisioner "file" {
    source      = "configure-static-dpf.sh"
    destination = "/tmp/nico-local-configure-static-dpf"
  }

  provisioner "file" {
    source      = "restore-ready.sh"
    destination = "/tmp/vm-nico-restore-ready"
  }

  provisioner "file" {
    source      = "vm-nico-restore-ready.service"
    destination = "/tmp/vm-nico-restore-ready.service"
  }

  provisioner "file" {
    source      = "first-boot.sh"
    destination = "/tmp/nico-local-first-boot"
  }

  provisioner "file" {
    source      = "publish-site-root.sh"
    destination = "/tmp/nico-local-publish-site-root"
  }

  provisioner "file" {
    source      = "configure-host-os.sh"
    destination = "/tmp/nico-local-configure-host-os"
  }

  provisioner "file" {
    source      = "record-registration-state.py"
    destination = "/tmp/nico-local-record-registration-state"
  }

  provisioner "file" {
    source      = "start-site-agent.sh"
    destination = "/tmp/nico-local-start-site-agent"
  }

  provisioner "file" {
    source      = "enable-kine-debug.sh"
    destination = "/tmp/nico-local-enable-kine-debug"
  }

  provisioner "file" {
    source      = "configure-dpf-bfb.sh"
    destination = "/tmp/nico-local-configure-dpf-bfb"
  }

  provisioner "file" {
    source      = "dpu-kubectl.sh"
    destination = "/tmp/nico-local-dpu-kubectl"
  }

  provisioner "file" {
    source      = var.nico_local_bmc_proxy_binary
    destination = "/tmp/nico-local-bmc-proxy"
  }

  provisioner "file" {
    source      = var.nico_local_dhcp_relay_binary
    destination = "/tmp/nico-local-dhcp-relay"
  }

  provisioner "file" {
    source      = var.nico_local_registry_proxy_binary
    destination = "/tmp/nico-local-registry-proxy"
  }

  provisioner "file" {
    source      = var.nico_local_firmware_installer_binary
    destination = "/tmp/nico-local-firmware-installer"
  }

  provisioner "file" {
    source      = var.nico_local_installer_media_binary
    destination = "/tmp/nico-local-installer-media"
  }

  provisioner "file" {
    source      = var.nico_local_host_firmware_installer_binary
    destination = "/tmp/nico-local-host-firmware-installer"
  }

  provisioner "file" {
    source      = var.nico_local_dpu_image
    destination = "/tmp/nico-local-dpu-image.vmi"
  }

  provisioner "file" {
    source      = var.nico_local_host_image
    destination = "/tmp/nico-local-host-image.vmi"
  }

  provisioner "file" {
    source      = "enable-dpf-compatibility.sh"
    destination = "/tmp/nico-local-enable-dpf-compatibility"
  }

  provisioner "file" {
    source      = "nico-local-dpf-compatibility.service"
    destination = "/tmp/nico-local-dpf-compatibility.service"
  }

  provisioner "file" {
    source      = "nico-local-dpf-registry-proxy.service"
    destination = "/tmp/nico-local-dpf-registry-proxy.service"
  }

  provisioner "file" {
    source      = "nico-local-dpf-redfish-proxy@.service"
    destination = "/tmp/nico-local-dpf-redfish-proxy@.service"
  }

  provisioner "file" {
    source      = "k8s/networks.yaml"
    destination = "/tmp/nico-local-networks.yaml"
  }

  provisioner "file" {
    source      = "k8s/dhcp-relay.yaml"
    destination = "/tmp/nico-local-dhcp-relay.yaml"
  }

  provisioner "file" {
    source      = "k8s/dhcp-relay-dpf.yaml"
    destination = "/tmp/nico-local-dhcp-relay-dpf.yaml"
  }

  provisioner "file" {
    source      = "k8s/pxe-patch.json"
    destination = "/tmp/nico-local-pxe-patch.json"
  }

  provisioner "file" {
    source      = "k8s/pxe-dpf-patch.json"
    destination = "/tmp/nico-local-pxe-dpf-patch.json"
  }

  provisioner "file" {
    source      = "k8s/external-services.yaml"
    destination = "/tmp/nico-local-external-services.yaml"
  }

  provisioner "file" {
    source      = "k8s/dpf-bfb-registry-service.yaml"
    destination = "/tmp/nico-local-dpf-bfb-registry-service.yaml"
  }

  provisioner "file" {
    source      = "check-published-services.sh"
    destination = "/tmp/nico-local-check-published-services"
  }

  provisioner "file" {
    source      = "quiesce-deployment.sh"
    destination = "/tmp/nico-local-quiesce-deployment"
  }

  provisioner "file" {
    source      = "../../bmc/bmc-mock/build.sh"
    destination = "/tmp/nico-bmc-mock-build"
  }

  provisioner "file" {
    source      = "../../bmc/bmc-mock/source.env"
    destination = "/tmp/nico-bmc-mock-source.env"
  }

  provisioner "file" {
    source      = "../../bmc/bmc-mock/image-reference.sh"
    destination = "/tmp/nico-bmc-mock-image-reference"
  }

  provisioner "file" {
    source      = "../../bmc/bmc-mock/configurable-dpu-firmware.patch"
    destination = "/tmp/nico-bmc-mock-configurable-dpu-firmware.patch"
  }

  provisioner "file" {
    source      = "../../bmc/bmc-mock/persistent-libvirt-boot-order.patch"
    destination = "/tmp/nico-bmc-mock-persistent-libvirt-boot-order.patch"
  }

  provisioner "file" {
    source      = "../../bmc/bmc-mock/once-libvirt-boot-override.patch"
    destination = "/tmp/nico-bmc-mock-once-libvirt-boot-override.patch"
  }

  provisioner "file" {
    source      = "../../bmc/bmc-mock/dpu-config-media.patch"
    destination = "/tmp/nico-bmc-mock-dpu-config-media.patch"
  }

  provisioner "file" {
    source      = "../../bmc/bmc-mock/boot-once-virtual-media.patch"
    destination = "/tmp/nico-bmc-mock-boot-once-virtual-media.patch"
  }

  provisioner "file" {
    source      = "../../bmc/bmc-mock/hpe-warm-reset.patch"
    destination = "/tmp/nico-bmc-mock-hpe-warm-reset.patch"
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo env BUILDX_GIT_INFO=false BUILDX_GIT_LABELS=false BUILDX_GIT_CHECK_DIRTY=false GOFLAGS=-buildvcs=false '{{ .Path }}'"
    script          = "provision.sh"
  }

  # Select the unchanged vendor HBN chart through NICo site configuration.
  provisioner "file" {
    source      = "../../../examples/nico-local-dpf/hbn"
    destination = "/tmp/"
  }

  provisioner "file" {
    source      = "../../../examples/nico-local-dpf/src/dpu-hardware-chart"
    destination = "/tmp/"
  }

  provisioner "file" {
    source      = "../../../examples/nico-local-dpf/cni-image"
    destination = "/tmp/"
  }

  provisioner "file" {
    source      = "../../../examples/nico-local-dpf/configure-ovs-cni.sh"
    destination = "/tmp/cni-image/configure.sh"
  }

  provisioner "file" {
    source      = var.nico_local_ovs_cni_artifacts == "" ? "/dev/null" : "${var.nico_local_ovs_cni_artifacts}/cni-image.tar.gz"
    destination = "/tmp/cni-image/cni-image.tar.gz"
  }

  provisioner "file" {
    source      = var.nico_local_ovs_cni_artifacts == "" ? "/dev/null" : "${var.nico_local_ovs_cni_artifacts}/cni-image.id"
    destination = "/tmp/cni-image/cni-image.id"
  }

  provisioner "file" {
    source      = var.nico_local_ovs_cni_artifacts == "" ? "/dev/null" : "${var.nico_local_ovs_cni_artifacts}/cni-image.ref"
    destination = "/tmp/cni-image/cni-image.ref"
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo env BUILDX_GIT_INFO=false BUILDX_GIT_LABELS=false BUILDX_GIT_CHECK_DIRTY=false GOFLAGS=-buildvcs=false '{{ .Path }}'"
    script          = "finalize.sh"
  }
}

locals {
  vm_format     = "qcow2"
  vm_arch       = var.nico_control_plane_arch
  vm_cpus       = "${var.nico_build_cpus}"
  vm_memory_mib = "${var.nico_build_memory_mib}"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", timeout = "30s", user = "vm", command = ["sh", "-ceu", "test -f /run/vm-nico-control-plane-ready; ip -d link show dev nico-vm-admin | grep -q ' bridge '; if grep -q '^NICO_OOB_MAC=' /etc/vm/environment; then ip -d link show dev nico-vm-oob | grep -q ' bridge '; fi; ip -d link show dev nico-vm-fabric | grep -q ' bridge '; test -d /var/lib/vm/nico-last-cert-refresh; test ! -d /var/lib/vm/nico-cert-refresh; /snap/bin/microk8s status --wait-ready >/dev/null; test \"$(/snap/bin/microk8s kubectl get nodes -o name)\" = node/nico-control-plane; /snap/bin/microk8s kubectl rollout status deployment/nico-api -n nico-system --timeout=10s >/dev/null; /snap/bin/microk8s kubectl rollout status deployment/nico-rest-api -n nico-rest --timeout=10s >/dev/null; sudo /usr/local/libexec/nico-local-check-published-services >/dev/null"], attempts = 100, interval = "20s" } })
}
