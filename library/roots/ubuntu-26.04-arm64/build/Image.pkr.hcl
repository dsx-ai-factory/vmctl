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
  vm_name = "library/ubuntu-26.04-arm64"
}

variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}

variable "ubuntu_image_url" {
  type    = string
  default = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-arm64.img"
}

variable "ubuntu_image_checksum" {
  type    = string
  default = "file:https://cloud-images.ubuntu.com/releases/resolute/release/SHA256SUMS"
}

variable "vm_accelerator" {
  type    = string
  default = "tcg"
  validation {
    condition     = contains(["kvm", "tcg"], var.vm_accelerator)
    error_message = "VM accelerator must be kvm or tcg."
  }
}

variable "vm_cpu_model" {
  type    = string
  default = "cortex-a72"
}

source "qemu" "ubuntu" {
  iso_url      = var.ubuntu_image_url
  iso_checksum = var.ubuntu_image_checksum
  disk_image   = true
  qemu_binary  = "qemu-system-aarch64"
  accelerator  = var.vm_accelerator
  machine_type = "virt"
  # QEMU 10 TCG can leave AAVMF spinning before disk boot with cpu=max.
  cpu_model            = var.vm_cpu_model
  efi_boot             = true
  efi_firmware_code    = "/usr/share/AAVMF/AAVMF_CODE.fd"
  efi_firmware_vars    = "/usr/share/AAVMF/AAVMF_VARS.fd"
  efi_drop_efivars     = true
  qemuargs             = [["-serial", "file:/tmp/vm-library-arm64-serial.log"]]
  headless             = true
  format               = "qcow2"
  disk_size            = "8G"
  output_directory     = "output/ubuntu"
  vm_name              = "ubuntu-26.04-arm64.qcow2"
  memory               = 2048
  cpus                 = 2
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "30m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-library-ubuntu-26-04-arm64\nlocal-hostname: vm-library-root\n"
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
  sources = ["source.qemu.ubuntu"]

  provisioner "file" {
    source      = "../first-boot.sh"
    destination = "/tmp/vm-library-first-boot"
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E '{{ .Path }}'"
    script          = "../provision.sh"
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/ubuntu/ubuntu-26.04-arm64.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "aarch64"
      "vm.cpus"       = "2"
      "vm.memory_mib" = "2048"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", timeout = "30s", user = "vm", command = ["systemctl", "is-active", "--quiet", "sshd-vsock.socket"] } })
    }
  }
}
