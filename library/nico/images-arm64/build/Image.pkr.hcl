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
  vm_name = "library/nico-images-arm64"
  vm_from = "library/nico-deps-arm64:latest"
  vm_input_paths = [
    "nico/images/arm64-services.Dockerfile",
    "nico/images/build-arm64-nico.sh",
    "nico/images/build-dhcp-server.sh",
    "nico/images/build-dpf-services.sh",
    "nico/images/build-dpu-agent.sh",
    "nico/images/cleanup-build-registry.sh",
    "nico/images/provision.sh",
    "nico/images/unbound.Dockerfile",
  ]
}

variable "nico_local_flint_binary" {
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

variable "nico_repository" {
  type    = string
  default = "https://github.com/NVIDIA/infra-controller.git"
}

variable "nico_version" {
  type    = string
  default = "cefabca687c50384d52161eea744349b947fb7ba"
  validation {
    condition = (
      length(var.nico_version) <= 128 &&
      can(regex("^[A-Za-z0-9][A-Za-z0-9._-]*$", var.nico_version)) &&
      length(regexall("\\.\\.", var.nico_version)) == 0 &&
      length(regexall("\\.$", var.nico_version)) == 0 &&
      length(regexall("\\.lock$", var.nico_version)) == 0
    )
    error_message = "The nico_version value must be a tag name or full lowercase commit SHA."
  }
}

variable "nico_image_tag" {
  type    = string
  default = "nico-local"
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

source "qemu" "nico_images" {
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
  output_directory     = "output/nico-images"
  vm_name              = "nico-images.qcow2"
  memory               = 24576
  cpus                 = 8
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "60m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-library-nico-images-arm64\nlocal-hostname: nico-control-plane\n"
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
  sources = ["source.qemu.nico_images"]

  provisioner "file" {
    destination = "/tmp/nico-build-defaults"
    content     = <<-ENVIRONMENT
      NICO_REPOSITORY='${var.nico_repository}'
      NICO_VERSION='${var.nico_version}'
      NICO_IMAGE_TAG='${var.nico_image_tag}'
    ENVIRONMENT
  }

  provisioner "file" {
    source      = "../../images/build-arm64-nico.sh"
    destination = "/tmp/nico-build-arm64"
  }

  provisioner "file" {
    source      = "../../images/build-dhcp-server.sh"
    destination = "/tmp/nico-build-dhcp-server"
  }

  provisioner "file" {
    source      = "../../images/build-dpu-agent.sh"
    destination = "/tmp/nico-build-dpu-agent"
  }

  provisioner "file" {
    source      = "../../images/build-dpf-services.sh"
    destination = "/tmp/nico-build-dpf-services"
  }

  provisioner "file" {
    source      = "../../images/cleanup-build-registry.sh"
    destination = "/tmp/nico-cleanup-build-registry"
  }

  provisioner "file" {
    source      = var.nico_local_flint_binary
    destination = "/tmp/nico-local-flint"
  }

  provisioner "file" {
    source      = "../../images/arm64-services.Dockerfile"
    destination = "/tmp/arm64-services.Dockerfile"
  }

  provisioner "file" {
    source      = "../../images/unbound.Dockerfile"
    destination = "/tmp/nico-unbound.Dockerfile"
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E '{{ .Path }}'"
    script          = "../../images/provision.sh"
  }
}

locals {
  vm_format     = "qcow2"
  vm_arch       = "aarch64"
  vm_cpus       = "8"
  vm_memory_mib = "16384"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", timeout = "30s", user = "vm", command = ["sh", "-ceu", "test -s /usr/share/nico/forge-scout; test ! -e /usr/share/nico/boot-artifacts/x86_64; test -s /usr/share/nico/source-version; test -s /usr/share/nico/source-revision; curl --fail --silent http://localhost:32000/v2/ >/dev/null"] } })
}
