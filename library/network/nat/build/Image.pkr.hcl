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
  vm_name        = "library/nat"
  vm_from        = "library/ubuntu-26.04-amd64:latest"
  vm_input_paths = ["runtime"]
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

source "qemu" "nat" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_size            = "8192M"
  output_directory     = "output/nat"
  vm_name              = "nat.qcow2"
  memory               = 1024
  cpus                 = 1
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-library-nat\nlocal-hostname: nat\n"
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
  sources = ["source.qemu.nat"]

  provisioner "file" {
    source      = "../install.sh"
    destination = "/tmp/vm-component-install"
  }

  provisioner "file" {
    source      = "../first-boot.sh"
    destination = "/tmp/vm-component-configure"
  }

  provisioner "file" {
    source      = "../netplan.yaml.tmpl"
    destination = "/tmp/vm-component-netplan"
  }

  provisioner "file" {
    source      = "../../../runtime/first-boot.sh"
    destination = "/tmp/vm-library-first-boot"
  }

  provisioner "file" {
    source      = "../../../runtime/vm-guest-environment.service"
    destination = "/tmp/vm-guest-environment.service"
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo env {{ .Vars }} '{{ .Path }}'"
    environment_vars = [
      "VM_LIBRARY_IMAGE=nat",
      "VM_LIBRARY_COMPONENT=network--nat",
    ]
    script = "../../../runtime/install-component.sh"
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/nat/nat.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "1"
      "vm.memory_mib" = "1024"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "cloud-init", success_marker = "VM-GUEST-ENV/1 READY", failure_marker = "VM-GUEST-ENV/1 ERROR" } })
    }
  }
}
