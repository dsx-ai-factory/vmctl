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

source "qemu" "host" {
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
  disk_size            = "8G"
  output_directory     = "output/host"
  vm_name              = "host.qcow2"
  memory               = 8192
  cpus                 = 1
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-nico-local-host-image\nlocal-hostname: nico-local-host\n"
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
  sources = ["source.qemu.host"]

  provisioner "file" {
    source      = "first-boot.sh"
    destination = "/tmp/vm-first-boot"
  }

  provisioner "file" {
    source      = "interface-discovery.sh"
    destination = "/tmp/vm-interface-discovery"
  }

  provisioner "file" {
    source      = "stage-pxe-boot.sh"
    destination = "/tmp/vm-nico-stage-host-pxe"
  }

  provisioner "file" {
    source      = "restore-ready.sh"
    destination = "/tmp/vm-nico-local-host-restore-ready"
  }

  provisioner "file" {
    source      = "vm-nico-local-host-ready.service"
    destination = "/tmp/vm-nico-local-host-ready.service"
  }

  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "sudo apt-get update",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends efibootmgr iputils-ping",
      "sudo install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot",
      "sudo install -m 0644 /tmp/vm-interface-discovery /usr/local/libexec/vm-interface-discovery",
      "sudo install -m 0755 /tmp/vm-nico-stage-host-pxe /usr/local/libexec/vm-nico-stage-host-pxe",
      "sudo install -m 0755 /tmp/vm-nico-local-host-restore-ready /usr/local/libexec/vm-nico-local-host-restore-ready",
      "sudo install -m 0644 /tmp/vm-nico-local-host-ready.service /etc/systemd/system/vm-nico-local-host-ready.service",
      "sudo systemctl enable vm-nico-local-host-ready.service",
      "sudo rm -rf /var/lib/apt/lists/*",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/host/host.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = var.nico_host_arch
      "vm.cpus"       = "1"
      "vm.memory_mib" = "8192"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["sh", "-ceu", ". /etc/vm/environment; test -f /run/vm-nico-local-host-ready; ip -4 -o address show dev host0 | grep -F \"inet $${ENDPOINT_ADDRESS%/*}/\" >/dev/null"], attempts = 100, interval = "2s", timeout = "3s" } })
    }
  }
}
