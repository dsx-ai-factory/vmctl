# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

packer {
  required_version = ">= 1.14.0"
  required_plugins {
    qemu = {
      version = "= 1.1.5"
      source = "github.com/hashicorp/qemu"
    }
  }
}
locals { vm_from = "library/ubuntu-26.04-arm64:latest" }
variable "vm_ssh_authorized_key" {
  type = string
  sensitive = true
}
variable "vm_ssh_private_key_file" {
  type = string
  sensitive = true
}
variable "vm_parent_url" { type = string }
variable "vm_parent_checksum" { type = string }
variable "vm_parent_virtual_size_bytes" { type = string }
variable "dpf_role" {
  type = string
  validation {
    condition = contains(["management", "control-plane", "host", "infrastructure", "probe"], var.dpf_role)
    error_message = "Choose a documented DPF VM role."
  }
}
variable "vm_accelerator" {
  type    = string
  default = "tcg"
}

variable "vm_cpu_model" {
  type    = string
  default = "cortex-a72"
}

source "qemu" "node" {
  iso_url = var.vm_parent_url
  iso_checksum = var.vm_parent_checksum
  disk_image = true
  qemu_binary = "qemu-system-aarch64"
  accelerator = var.vm_accelerator
  machine_type = "virt"
  cpu_model = var.vm_cpu_model
  efi_boot = true
  efi_firmware_code = "/usr/share/AAVMF/AAVMF_CODE.fd"
  efi_firmware_vars = "/usr/share/AAVMF/AAVMF_VARS.fd"
  efi_drop_efivars = true
  headless = true
  format = "qcow2"
  use_backing_file = true
  skip_compaction = true
  disk_size = "32G"
  output_directory = "output/node"
  vm_name = "node.qcow2"
  memory = 4096
  cpus = 2
  ssh_username = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout = "20m"
  shutdown_command = "sudo shutdown -P now"
  cd_label = "cidata"
  cd_content = {
    "meta-data" = "instance-id: dpf-image-build\nlocal-hostname: dpf-image-build\n"
    "user-data" = <<-CLOUD
      #cloud-config
      users:
        - name: vm
          groups: [adm, sudo]
          shell: /bin/bash
          sudo: ALL=(ALL) NOPASSWD:ALL
          ssh_authorized_keys:
            - ${var.vm_ssh_authorized_key}
      ssh_pwauth: false
    CLOUD
  }
}
build {
  sources = ["source.qemu.node"]
  provisioner "file" {
    source = "../../versions.env"
    destination = "/tmp/dpf-versions.env"
  }
  provisioner "file" {
    content = var.dpf_role
    destination = "/tmp/dpf-role"
  }
  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E '{{ .Path }}'"
    script = "install.sh"
  }
}
locals {
  vm_format = "qcow2"
  vm_arch = "aarch64"
  vm_cpus = "2"
  vm_memory_mib = "2048"
  vm_ssh_user = "vm"
  vm_probes = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", timeout = "30s" } })
}
