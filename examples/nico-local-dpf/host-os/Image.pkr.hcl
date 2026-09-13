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
  host_is_aarch64 = var.nico_host_arch == "aarch64"
  vm_from         = local.host_is_aarch64 ? "library/ubuntu-26.04-arm64:latest" : "library/ubuntu-26.04-amd64:latest"
}

variable "nico_host_arch" {
  type    = string
  default = "x86_64"
  validation {
    condition     = contains(["x86_64", "aarch64"], var.nico_host_arch)
    error_message = "NICo host architecture must be x86_64 or aarch64."
  }
}

variable "nico_local_tenant_bgp_binary" {
  type = string
}
variable "nico_local_vf_link_binary" { type = string }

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

source "qemu" "host_os" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  qemu_binary          = local.host_is_aarch64 ? "qemu-system-aarch64" : "qemu-system-x86_64"
  accelerator          = "kvm"
  machine_type         = local.host_is_aarch64 ? "virt" : "q35"
  cpu_model            = "host"
  efi_boot             = local.host_is_aarch64
  efi_firmware_code    = local.host_is_aarch64 ? "/usr/share/AAVMF/AAVMF_CODE.fd" : null
  efi_firmware_vars    = local.host_is_aarch64 ? "/usr/share/AAVMF/AAVMF_VARS.fd" : null
  efi_drop_efivars     = local.host_is_aarch64
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_discard         = "unmap"
  disk_detect_zeroes   = "unmap"
  disk_size            = "12G"
  output_directory     = "output/host-os"
  vm_name              = "host-os.qcow2"
  memory               = 4096
  cpus                 = 2
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-nico-local-host-os\nlocal-hostname: nico-local-host-os\n"
    "user-data" = <<-CLOUD
      #cloud-config
      users:
        - name: vm
          groups: [adm, sudo]
          shell: /bin/bash
          sudo: ALL=(ALL) NOPASSWD:ALL
          ssh_authorized_keys:
            - ${var.vm_ssh_authorized_key}
      disable_root: true
      ssh_pwauth: false
    CLOUD
  }
}

build {
  sources = ["source.qemu.host_os"]
  provisioner "file" {
    source      = "91-nico-local-fmds.cfg"
    destination = "/tmp/91-nico-local-fmds.cfg"
  }
  provisioner "file" {
    source      = "05-nico-local-admin.network"
    destination = "/tmp/05-nico-local-admin.network"
  }
  provisioner "file" {
    source      = "nico-local-tenant-bgp.service"
    destination = "/tmp/nico-local-tenant-bgp.service"
  }
  provisioner "file" {
    source      = var.nico_local_tenant_bgp_binary
    destination = "/tmp/nico-local-tenant-bgp"
  }
  provisioner "file" {
    source      = var.nico_local_vf_link_binary
    destination = "/tmp/nico-local-vf-link"
  }
  provisioner "file" {
    source      = "../dpu/nico-local-vf-link@.service"
    destination = "/tmp/nico-local-vf-link@.service"
  }
  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "sudo apt-get update",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends curl frr netcat-openbsd iproute2 ethtool",
      "sudo rm -rf /var/lib/apt/lists/*",
      "sudo install -m 0644 /tmp/91-nico-local-fmds.cfg /etc/cloud/cloud.cfg.d/91-nico-local-fmds.cfg",
      "sudo install -m 0644 /tmp/05-nico-local-admin.network /etc/systemd/network/05-nico-local-admin.network",
      "sudo install -m 0755 /tmp/nico-local-tenant-bgp /usr/local/libexec/nico-local-tenant-bgp",
      "sudo install -m 0755 /tmp/nico-local-vf-link /usr/local/libexec/nico-local-vf-link",
      "sudo install -m 0644 /tmp/nico-local-vf-link@.service /etc/systemd/system/nico-local-vf-link@.service",
      "sudo install -m 0644 /tmp/nico-local-tenant-bgp.service /etc/systemd/system/nico-local-tenant-bgp.service",
      "sudo sed -i 's/^bgpd=no/bgpd=yes/' /etc/frr/daemons",
      "sudo systemctl daemon-reload",
      "sudo systemctl enable frr.service nico-local-tenant-bgp.service",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }
}

locals {
  vm_format     = "qcow2"
  vm_arch       = var.nico_host_arch
  vm_cpus       = "2"
  vm_memory_mib = "4096"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm" } })
}
