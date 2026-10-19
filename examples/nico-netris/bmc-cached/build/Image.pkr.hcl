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
  vm_name = "nico-netris/bmc-cached"
  vm_from = var.image_parent
}
variable "image_parent" {
  type = string
  default = "nico-netris/bmc"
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
source "qemu" "component" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  qemu_binary          = "qemu-system-aarch64"
  machine_type         = "virt"
  accelerator          = "kvm"
  cpu_model            = "host"
  efi_boot             = true
  efi_firmware_code    = "/usr/share/AAVMF/AAVMF_CODE.fd"
  efi_firmware_vars    = "/usr/share/AAVMF/AAVMF_VARS.fd"
  efi_drop_efivars     = true
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_size            = "80G"
  output_directory     = "output/bmc-cached"
  vm_name              = "bmc-cached.qcow2"
  memory               = 2048
  cpus                 = 2
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "15m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-nico-netris-bmc-cached\nlocal-hostname: bmc-cached\n"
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
  sources = ["source.qemu.component"]
  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E {{ .Vars }} '{{ .Path }}'"
    script = "install.sh"
  }
}
locals {
  vm_format = "qcow2"
  vm_arch = "aarch64"
  vm_cpus = "1"
  vm_memory_mib = "1024"
  vm_ssh_user = "vm"
  vm_probes = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["curl", "--fail", "--silent", "--show-error", "--insecure", "https://127.0.0.1/redfish/v1/"], attempts = 100, interval = "4s", timeout = "3s" } })
}
