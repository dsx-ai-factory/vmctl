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

source "qemu" "worker" {
  iso_url          = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  iso_checksum     = "sha256:9dc7c5363c0146a08ba0c9aa834d82c2c6dfbb1c471ad9a2f0aba1189e21be05"
  disk_image       = true
  accelerator      = "kvm"
  headless         = true
  format           = "qcow2"
  disk_size        = "4G"
  output_directory = "output/worker"
  vm_name          = "worker.qcow2"
  memory           = 1024
  cpus             = 1

  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"

  cd_label = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-getting-started-worker\nlocal-hostname: getting-started-worker\n"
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
  sources = ["source.qemu.worker"]

  provisioner "file" {
    destination = "/tmp/vm-first-boot"
    content     = <<-SCRIPT
      #!/bin/sh
      set -eu
      . /etc/vm/environment
      : "$${DHCP_ROLE:?DHCP_ROLE must be client}"
      [ "$DHCP_ROLE" = client ] || { echo "DHCP_ROLE must be client" >&2; exit 1; }
      interface=$(ip -o link show | awk -F': ' '$2 != "lo" {sub(/@.*/, "", $2); print $2; exit}')
      [ -n "$interface" ] || { echo "no Ethernet interface found" >&2; exit 1; }
      rm -f /etc/netplan/50-cloud-init.yaml
      umask 077
      cat > /etc/netplan/90-getting-started.yaml <<NETPLAN
      network:
        version: 2
        ethernets:
          $interface:
            dhcp4: true
      NETPLAN
      umask 022
      netplan apply
      for attempt in $(seq 1 60); do
        ip -4 -o address show dev "$interface" scope global | grep -q . && break
        sleep 1
      done
      ip -4 -o address show dev "$interface" scope global | grep -q .
    SCRIPT
  }

  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "sudo apt-get update",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y nginx",
      "echo 'vm getting started reached nginx' | sudo tee /var/www/html/index.html >/dev/null",
      "sudo install -d -m 0755 /usr/local/libexec",
      "sudo install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot",
      "sudo systemctl enable nginx",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/worker/worker.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "1"
      "vm.memory_mib" = "1024"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", attempts = 90, interval = "2s", timeout = "3s" } })
    }
  }
}
