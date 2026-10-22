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

source "qemu" "bmc" {
  cpu_model            = var.vm_cpu_model
  iso_url              = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  iso_checksum         = "file:https://cloud-images.ubuntu.com/releases/resolute/release/SHA256SUMS"
  disk_image           = true
  accelerator          = var.vm_accelerator
  headless             = true
  format               = "qcow2"
  disk_size            = "4G"
  output_directory     = "output/bmc"
  vm_name              = "bmc.qcow2"
  memory               = 1024
  cpus                 = 1
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: bmc-redfish-bmc\nlocal-hostname: bmc-bmc\n"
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
  sources = ["source.qemu.bmc"]

  provisioner "file" {
    source      = "${path.root}/redfish-service.py"
    destination = "/tmp/redfish-service.py"
  }
  provisioner "file" {
    destination = "/tmp/90-bmc.yaml"
    content     = <<-NETPLAN
      network:
        version: 2
        ethernets:
          enp0s3:
            dhcp4: true
    NETPLAN
  }
  provisioner "file" {
    destination = "/tmp/bmc-redfish.service"
    content     = <<-UNIT
      [Unit]
      Description=Minimal BMC Redfish service
      After=network-online.target
      Wants=network-online.target
      [Service]
      ExecStart=/usr/local/libexec/bmc-redfish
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
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y openssl socat",
      "sudo install -d -m 0755 /etc/bmc-redfish /usr/local/libexec /var/lib/bmc-redfish",
      "sudo install -m 0755 /tmp/redfish-service.py /usr/local/libexec/bmc-redfish",
      "sudo openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj '/CN=bmc-bmc' -keyout /etc/bmc-redfish/server.key -out /etc/bmc-redfish/server.crt",
      "sudo chmod 0600 /etc/bmc-redfish/server.key",
      "sudo install -m 0644 /tmp/90-bmc.yaml /etc/netplan/90-bmc.yaml",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "sudo install -m 0644 /tmp/bmc-redfish.service /etc/systemd/system/bmc-redfish.service",
      "sudo install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service",
      "sudo systemctl enable bmc-redfish.service vm-vsock-ssh.service",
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
