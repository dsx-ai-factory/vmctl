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
variable "nico_fabric_arch" {
  type    = string
  default = "x86_64"
  validation {
    condition     = contains(["x86_64", "aarch64"], var.nico_fabric_arch)
    error_message = "NICo fabric architecture must be x86_64 or aarch64."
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
locals {
  arm     = var.nico_fabric_arch == "aarch64"
  vm_from = local.arm ? "library/tor-arm64:latest" : "library/tor-amd64:latest"
}
variable "vm_accelerator" {
  type    = string
  default = "tcg"
}

variable "vm_cpu_model" {
  type    = string
  default = "qemu64"
}

source "qemu" "fabric" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  qemu_binary          = local.arm ? "qemu-system-aarch64" : "qemu-system-x86_64"
  machine_type         = local.arm ? "virt" : "q35"
  accelerator          = var.vm_accelerator
  cpu_model            = var.vm_cpu_model
  efi_boot             = local.arm
  efi_firmware_code    = local.arm ? "/usr/share/AAVMF/AAVMF_CODE.fd" : null
  efi_firmware_vars    = local.arm ? "/usr/share/AAVMF/AAVMF_VARS.fd" : null
  efi_drop_efivars     = local.arm
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_size            = "8G"
  output_directory     = "output/fabric"
  vm_name              = "fabric.qcow2"
  memory               = 2048
  cpus                 = 2
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "15m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: nico-local-fabric-image\nlocal-hostname: nico-fabric\n"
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
  sources = ["source.qemu.fabric"]
  provisioner "file" {
    source      = "nat.py"
    destination = "/tmp/nico-cluster-nat.py"
  }
  provisioner "file" {
    source      = "first-boot.sh"
    destination = "/tmp/nico-fabric-first-boot"
  }
  provisioner "file" {
    source      = "peers.awk"
    destination = "/tmp/nico-fabric-peers.awk"
  }
  provisioner "file" {
    source      = "nico-local-fabric.service"
    destination = "/tmp/nico-local-fabric.service"
  }
  provisioner "file" {
    source      = "frr.conf"
    destination = "/tmp/nico-fabric-frr.conf"
  }
  provisioner "file" {
    source      = "05-nico-fabric.network"
    destination = "/tmp/05-nico-fabric.network"
  }
  provisioner "file" {
    source      = "05-nico-cp-uplink.network"
    destination = "/tmp/05-nico-cp-uplink.network"
  }
  provisioner "file" {
    source      = "service-bgp.py"
    destination = "/tmp/nico-service-bgp.py"
  }
  # The builder has only its SSH NIC. Validate FRR here; required topology
  provisioner "file" {
    source      = "evpn-gateway.py"
    destination = "/tmp/nico-evpn-gateway.py"
  }
  provisioner "file" {
    source      = "nico-local-evpn-gateway.service"
    destination = "/tmp/nico-local-evpn-gateway.service"
  }
  provisioner "file" {
    source      = "nico-local-evpn-gateway.timer"
    destination = "/tmp/nico-local-evpn-gateway.timer"
  }
  # discovery runs at deployed boot before the readiness marker is created.
  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "sudo apt-get update",
      "sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends nftables python3",
      "sudo install -m 0755 /tmp/nico-cluster-nat.py /usr/local/libexec/nico-local-cluster-nat",
      "sudo dpkg-query -W frr",
      "sudo install -m 0755 /tmp/nico-evpn-gateway.py /usr/local/libexec/nico-local-evpn-gateway",
      "sudo install -m 0644 /tmp/nico-local-evpn-gateway.service /tmp/nico-local-evpn-gateway.timer /etc/systemd/system/",
      "sudo systemctl enable nico-local-evpn-gateway.timer",
      "sudo install -m 0755 /tmp/nico-service-bgp.py /usr/local/libexec/nico-local-service-bgp",
      "sudo install -m 0755 /tmp/nico-fabric-first-boot /usr/local/libexec/nico-local-fabric",
      "sudo install -m 0644 /tmp/nico-fabric-peers.awk /usr/local/libexec/nico-local-fabric-peers.awk",
      "sudo install -m 0644 /tmp/nico-local-fabric.service /etc/systemd/system/nico-local-fabric.service",
      "sudo install -o frr -g frr -m 0640 /tmp/nico-fabric-frr.conf /etc/frr/frr.conf",
      "sudo vtysh -C -f /etc/frr/frr.conf",
      "sudo install -m 0644 /tmp/05-nico-fabric.network /etc/systemd/network/05-nico-fabric.network",
      "sudo install -m 0644 /tmp/05-nico-cp-uplink.network /etc/systemd/network/05-nico-cp-uplink.network",
      "sudo systemctl enable frr.service nico-local-fabric.service",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }
}
locals {
  vm_format     = "qcow2"
  vm_arch       = var.nico_fabric_arch
  vm_cpus       = "2"
  vm_memory_mib = "2048"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["sh", "-ec", "test -f /run/nico-fabric-ready; systemctl is-active --quiet frr; sudo -n vtysh -c 'show bgp summary json' >/dev/null"], timeout = "30s", interval = "3s", attempts = 100 } })
}
