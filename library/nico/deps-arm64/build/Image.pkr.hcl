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
  vm_name = "library/nico-deps-arm64"
  vm_from = "library/ubuntu-26.04-arm64:latest"
  vm_input_paths = [
    "nico/deps/clean-apt-cache.sh",
    "nico/deps/cleanup-containerd-image.py",
    "nico/deps/configure-containerd-storage.py",
    "nico/deps/enable-addons.sh",
    "nico/deps/first-boot.sh",
    "nico/deps/helm.sh",
    "nico/deps/kubectl.sh",
    "nico/deps/provision.sh",
    "nico/deps/wait-registry.sh",
  ]
}

variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}

variable "microk8s_channel" {
  type    = string
  default = "1.34/stable"
}

variable "vm_parent_url" { type = string }
variable "vm_parent_checksum" { type = string }
variable "vm_parent_virtual_size_bytes" { type = string }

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

source "qemu" "nico_deps" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  qemu_binary          = "qemu-system-aarch64"
  accelerator          = var.vm_accelerator
  machine_type         = "virt"
  cpu_model            = var.vm_cpu_model
  efi_boot             = true
  efi_firmware_code    = "/usr/share/AAVMF/AAVMF_CODE.fd"
  efi_firmware_vars    = "/usr/share/AAVMF/AAVMF_VARS.fd"
  efi_drop_efivars     = true
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_discard         = "unmap"
  disk_detect_zeroes   = "unmap"
  disk_size            = "220G"
  output_directory     = "output/nico-deps"
  vm_name              = "nico-deps.qcow2"
  memory               = 8192
  cpus                 = 4
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "45m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-library-nico-deps-arm64\nlocal-hostname: nico-control-plane\n"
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
  sources = ["source.qemu.nico_deps"]

  provisioner "file" {
    destination = "/tmp/nico-microk8s-defaults"
    content     = <<-ENVIRONMENT
      VM_NICO_MICROK8S_CHANNEL='${var.microk8s_channel}'
    ENVIRONMENT
  }

  provisioner "file" {
    source      = "../../deps/first-boot.sh"
    destination = "/tmp/vm-first-boot"
  }

  provisioner "file" {
    source      = "../../deps/kubectl.sh"
    destination = "/tmp/kubectl"
  }

  provisioner "file" {
    source      = "../../deps/helm.sh"
    destination = "/tmp/helm"
  }

  provisioner "file" {
    source      = "../../deps/enable-addons.sh"
    destination = "/tmp/vm-nico-enable-addons"
  }

  provisioner "file" {
    source      = "../../deps/wait-registry.sh"
    destination = "/tmp/vm-nico-wait-registry"
  }

  provisioner "file" {
    source      = "../../deps/configure-containerd-storage.py"
    destination = "/tmp/vm-nico-configure-containerd-storage"
  }

  provisioner "file" {
    source      = "../../deps/cleanup-containerd-image.py"
    destination = "/tmp/vm-nico-cleanup-containerd-image"
  }

  provisioner "file" {
    source      = "../../deps/clean-apt-cache.sh"
    destination = "/tmp/vm-nico-clean-apt-cache"
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E '{{ .Path }}'"
    script          = "../../deps/provision.sh"
  }
}

locals {
  vm_format     = "qcow2"
  vm_arch       = "aarch64"
  vm_cpus       = "8"
  vm_memory_mib = "16384"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", timeout = "30s", user = "vm", command = ["sh", "-ceu", "test -f /run/vm-nico-microk8s-ready; /snap/bin/microk8s status --wait-ready >/dev/null"] } })
}
