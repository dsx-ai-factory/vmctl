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
  vm_from = "library/ubuntu-26.04-amd64"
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
variable "ubuntu_iso_url" {
  type    = string
  default = "https://releases.ubuntu.com/26.04/ubuntu-26.04-live-server-amd64.iso"
}
variable "ubuntu_iso_checksum" {
  type    = string
  default = "sha256:dec49008a71f6098d0bcfc822021f4d042d5f2db279e4d75bdd981304f1ca5d9"
}

source "qemu" "pxe" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  accelerator          = "kvm"
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_size            = "8G"
  output_directory     = "output/pxe"
  vm_name              = "pxe.qcow2"
  memory               = 2048
  cpus                 = 2
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "15m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-library-pxe\nlocal-hostname: pxe\n"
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
  sources = ["source.qemu.pxe"]
  provisioner "file" {
    source      = "first-boot.sh"
    destination = "/tmp/vm-first-boot"
  }
  provisioner "file" {
    source      = "prepare-payload.sh"
    destination = "/tmp/prepare-payload"
  }
  provisioner "shell" {
    execute_command  = "chmod +x '{{ .Path }}'; sudo env {{ .Vars }} '{{ .Path }}'"
    environment_vars = ["UBUNTU_ISO_URL=${var.ubuntu_iso_url}", "UBUNTU_ISO_CHECKSUM=${var.ubuntu_iso_checksum}", "VM_SSH_AUTHORIZED_KEY=${var.vm_ssh_authorized_key}"]
    inline           = ["/bin/bash /tmp/prepare-payload"]
  }
  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/pxe/pxe.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "2"
      "vm.memory_mib" = "2048"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "cloud-init", success_marker = "VM-GUEST-ENV/1 READY", failure_marker = "VM-GUEST-ENV/1 ERROR" } })
    }
  }
}
