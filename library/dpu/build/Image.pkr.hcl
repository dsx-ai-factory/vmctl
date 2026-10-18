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
  vm_name = "library/dpu"
  # Match BlueField's Ubuntu userspace, including nsenter used by native HBN.
  vm_from = "library/ubuntu-24.04-arm64:latest"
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

source "qemu" "dpu" {
  iso_url      = var.vm_parent_url
  iso_checksum = var.vm_parent_checksum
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
  qemuargs             = [["-serial", "file:/tmp/vm-library-dpu-serial.log"]]
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_size            = "16G"
  output_directory     = "output/dpu"
  vm_name              = "dpu.qcow2"
  memory               = 4096
  cpus                 = 2
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "30m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-library-dpu\nlocal-hostname: dpu\n"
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
  sources = ["source.qemu.dpu"]

  provisioner "file" {
    source      = "inputs/nico-hardware-shim"
    destination = "/tmp/nico-hardware-shim"
    generated   = true
  }

  provisioner "file" {
    source      = "inputs/nico-flint"
    destination = "/tmp/nico-flint"
    generated   = true
  }

  provisioner "file" {
    source      = "nico-hardware-shim.service"
    destination = "/tmp/nico-hardware-shim.service"
  }

  provisioner "file" {
    source      = "vm-nico-dpu-agent.service"
    destination = "/tmp/vm-nico-dpu-agent.service"
  }

  provisioner "file" {
    source      = "vm-nico-dhcp-server.service"
    destination = "/tmp/vm-nico-dhcp-server.service"
  }

  provisioner "file" {
    source      = "vm-nico-agent-filesystem.conf"
    destination = "/tmp/vm-nico-agent-filesystem.conf"
  }

  provisioner "file" {
    source      = "vm-dpu-mst.service"
    destination = "/tmp/vm-dpu-mst.service"
  }

  provisioner "file" {
    source      = "install-mlx5-driver.sh"
    destination = "/tmp/install-mlx5-driver.sh"
  }

  provisioner "file" {
    source      = "inputs/dma-driver/mlx5_packet_dma.c"
    destination = "/tmp/mlx5_packet_dma.c"
  }

  provisioner "file" {
    source      = "inputs/dma-driver/Makefile"
    destination = "/tmp/mlx5-packet-dma.Makefile"
  }

  provisioner "file" {
    source      = "inputs/dma-driver/dkms.conf"
    destination = "/tmp/mlx5-packet-dma.dkms.conf"
  }

  provisioner "file" {
    source      = "inputs/mlx5-backend"
    destination = "/tmp/mlx5-backend"
    generated   = true
  }

  provisioner "file" {
    source      = "mlx5-backend-start"
    destination = "/tmp/mlx5-backend-start"
  }

  provisioner "file" {
    source      = "mlx5-backend-network"
    destination = "/tmp/mlx5-backend-network"
  }

  provisioner "file" {
    source      = "mlx5-ovsdb-prepare"
    destination = "/tmp/mlx5-ovsdb-prepare"
  }

  provisioner "file" {
    source      = "mlx5-ovsdb.service"
    destination = "/tmp/mlx5-ovsdb.service"
  }

  provisioner "file" {
    source      = "mlx5-ovs.service"
    destination = "/tmp/mlx5-ovs.service"
  }

  provisioner "file" {
    source      = "mlx5-backend.service"
    destination = "/tmp/mlx5-backend.service"
  }

  provisioner "file" {
    source      = "inputs/nico_scout_binary"
    destination = "/tmp/forge-scout"
  }

  provisioner "file" {
    source      = "inputs/nico_local_firmware_media_binary"
    destination = "/tmp/nico-local-dpf-media-seed"
  }

  provisioner "file" {
    source      = "inputs/nico_local_hardware_init_binary"
    destination = "/tmp/nico-local-hardware-init"
  }

  provisioner "file" {
    source      = "inputs/nico_local_firmware_installer_binary"
    destination = "/tmp/nico-local-firmware-installer"
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E '{{ .Path }}'"
    script          = "provision.sh"
  }
}

locals {
  vm_format     = "qcow2"
  vm_arch       = "aarch64"
  vm_cpus       = "2"
  vm_memory_mib = "2048"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", timeout = "30s", user = "vm", command = ["sh", "-ceu", "test \"$(uname -m)\" = aarch64; systemctl is-active --quiet openvswitch-switch; command -v podman; command -v ovs-vsctl; command -v openssl; command -v nico-hardware-shim; command -v flint; systemctl cat nico-hardware-shim.service vm-nico-dpu-agent.service vm-nico-dhcp-server.service >/dev/null"] } })
}
