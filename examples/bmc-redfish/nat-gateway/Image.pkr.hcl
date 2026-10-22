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

variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}

variable "vm_accelerator" {
  type    = string
  default = "tcg"
}

variable "vm_cpu_model" {
  type    = string
  default = "qemu64"
}

source "qemu" "nat_gateway" {
  cpu_model            = var.vm_cpu_model
  iso_url              = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  iso_checksum         = "file:https://cloud-images.ubuntu.com/releases/resolute/release/SHA256SUMS"
  disk_image           = true
  accelerator          = var.vm_accelerator
  headless             = true
  format               = "qcow2"
  disk_size            = "4G"
  output_directory     = "output/nat-gateway"
  vm_name              = "nat-gateway.qcow2"
  memory               = 1024
  cpus                 = 1
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: bmc-redfish-nat\nlocal-hostname: bmc-nat\n"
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
  sources = ["source.qemu.nat_gateway"]

  provisioner "file" {
    destination = "/tmp/90-bmc-nat.yaml"
    content     = <<-NETPLAN
      network:
        version: 2
        ethernets:
          enp0s3:
            addresses: [10.91.0.1/24]
          enp0s4:
            addresses: [10.90.0.1/24]
          enp0s7:
            dhcp4: true
            optional: true
          ens3:
            dhcp4: true
            optional: true
    NETPLAN
  }

  provisioner "file" {
    destination = "/tmp/bmc-nat.nft"
    content     = <<-NFT
      table inet bmc_nat {
        chain postrouting {
          type nat hook postrouting priority srcnat; policy accept;
          oifname { "enp0s7", "ens3" } masquerade
        }
      }
    NFT
  }

  provisioner "file" {
    destination = "/tmp/bmc-dnsmasq.conf"
    content     = <<-DNSMASQ
      interface=enp0s3
      interface=enp0s4
      bind-interfaces
      resolv-file=/run/systemd/resolve/resolv.conf
    DNSMASQ
  }

  provisioner "file" {
    destination = "/tmp/bmc-dhcp-relay.service"
    content     = <<-UNIT
      [Unit]
      Description=Relay dataplane DHCP and PXE requests to the admin-plane server
      After=network-online.target
      Wants=network-online.target
      [Service]
      ExecStart=/usr/sbin/dhcrelay -d -4 -i enp0s3 -i enp0s4 10.90.0.2
      Restart=always
      [Install]
      WantedBy=multi-user.target
    UNIT
  }

  provisioner "file" {
    destination = "/tmp/vm-vsock-ssh.service"
    content     = <<-UNIT
      [Unit]
      Description=Bridge VM vsock to local SSH
      After=ssh.service
      Requires=ssh.service
      [Service]
      ExecStart=/usr/bin/socat VSOCK-LISTEN:22,reuseaddr,fork TCP:127.0.0.1:22
      Restart=always
      [Install]
      WantedBy=multi-user.target
    UNIT
  }

  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "sudo apt-get update",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y dnsmasq isc-dhcp-relay nftables socat",
      "sudo install -m 0644 /tmp/90-bmc-nat.yaml /etc/netplan/90-bmc-nat.yaml",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "echo 'net.ipv4.ip_forward=1' | sudo tee /etc/sysctl.d/90-bmc-nat.conf >/dev/null",
      "sudo install -m 0644 /tmp/bmc-nat.nft /etc/nftables.conf",
      "sudo install -m 0644 /tmp/bmc-dnsmasq.conf /etc/dnsmasq.d/bmc-nat.conf",
      "sudo install -m 0644 /tmp/bmc-dhcp-relay.service /etc/systemd/system/bmc-dhcp-relay.service",
      "sudo install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service",
      "sudo systemctl disable isc-dhcp-relay.service 2>/dev/null || true",
      "sudo systemctl enable dnsmasq nftables bmc-dhcp-relay.service vm-vsock-ssh.service",
      "sudo cloud-init clean --logs"
    ]
  }
}

locals {
  vm_format     = "qcow2"
  vm_arch       = "x86_64"
  vm_cpus       = "1"
  vm_memory_mib = "1024"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm" } })
}
