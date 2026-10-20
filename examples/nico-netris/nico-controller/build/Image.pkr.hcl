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
  vm_name = "nico-netris/nico-controller"
  vm_from = var.image_parent
}
variable "image_parent" {
  type = string
  default = "nico-netris/nico-controller-lab"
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
  disk_size            = "220G"
  output_directory     = "output/nico-netris-controller"
  vm_name              = "nico-netris-controller.qcow2"
  memory               = 32768
  cpus                 = 16
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "15m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-nico-netris-controller\nlocal-hostname: nico-control-plane\n"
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
  provisioner "file" {
    source = "inputs/shared"
    destination = "/tmp/"
  }
  provisioner "file" {
    sources = ["startup.py", "check-ready.py", "first-boot.sh", "configure-runtime.sh", "prepare-control-plane.sh"]
    destination = "/tmp/"
  }
  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E {{ .Vars }} '{{ .Path }}'"
    script = "install.sh"
  }
}
locals {
  vm_format = "qcow2"
  vm_arch = "aarch64"
  vm_cpus = "16"
  vm_memory_mib = "32768"
  vm_ssh_user = "vm"
  vm_probes = jsonencode({
    version = 1
    readiness = {
      provider = "ssh", user = "vm", timeout = "45s", interval = "15s", attempts = 100
      command = ["sudo", "-n", "python3", "/usr/local/libexec/nico-netris-check-ready.py"]
    }
    health = {
      provider = "ssh", user = "vm", timeout = "45s", attempts = 1
      command = ["sudo", "-n", "python3", "/usr/local/libexec/nico-netris-check-ready.py"]
    }
  })
}
