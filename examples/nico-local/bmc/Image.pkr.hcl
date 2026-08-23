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

variable "nico_redfish_overlay_binary" {
  type = string
}

variable "nico_redfish_overlay_service" {
  type = string
}

variable "nico_bmc_image" {
  type    = string
  default = "10.0.2.2:5000/nico/bmc-mock:nico-local"
}

source "qemu" "bmc" {
  iso_url              = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  iso_checksum         = "sha256:9dc7c5363c0146a08ba0c9aa834d82c2c6dfbb1c471ad9a2f0aba1189e21be05"
  disk_image           = true
  accelerator          = "kvm"
  headless             = true
  format               = "qcow2"
  disk_size            = "8G"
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
    "meta-data" = "instance-id: vm-nico-local-bmc-image\nlocal-hostname: nico-local-bmc\n"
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
    destination = "/tmp/nico-local-defaults"
    content     = <<-ENVIRONMENT
      NICO_BMC_IMAGE='${var.nico_bmc_image}'
      NICO_REDFISH_POWER_VSOCK_PORT='4051'
    ENVIRONMENT
  }
  provisioner "file" {
    source      = "first-boot.sh"
    destination = "/tmp/vm-first-boot"
  }
  provisioner "file" {
    source      = "run-bmc.sh"
    destination = "/tmp/run-bmc"
  }
  provisioner "file" {
    source      = "vm-nico-bmc.service"
    destination = "/tmp/vm-nico-bmc.service"
  }
  provisioner "file" {
    source      = var.nico_redfish_overlay_binary
    destination = "/tmp/nico-redfish-overlay"
  }
  provisioner "file" {
    source      = var.nico_redfish_overlay_service
    destination = "/tmp/nico-redfish-overlay.service"
  }
  provisioner "file" {
    destination = "/tmp/vm-vsock-ssh.service"
    content = <<-UNIT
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
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y podman socat",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "sudo rm -f /etc/netplan/50-cloud-init.yaml",
      "sudo install -d -m 0755 /usr/local/bin /usr/local/libexec /etc/containers/registries.conf.d /etc/vm",
      "sudo install -m 0644 /tmp/nico-local-defaults /etc/vm/nico-local-defaults",
      "sudo install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot",
      "sudo install -m 0755 /tmp/run-bmc /usr/local/libexec/vm-nico-run-bmc",
      "sudo install -m 0755 /tmp/nico-redfish-overlay /usr/local/bin/nico-redfish-overlay",
      "sudo install -m 0644 /tmp/vm-nico-bmc.service /etc/systemd/system/vm-nico-bmc.service",
      "sudo install -m 0644 /tmp/nico-redfish-overlay.service /etc/systemd/system/nico-redfish-overlay.service",
      "sudo install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service",
      "sudo systemctl enable vm-vsock-ssh.service",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/bmc/bmc.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "1"
      "vm.memory_mib" = "1024"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["test", "-f", "/run/vm-nico-bmc-ready"], attempts = 100, interval = "4s", timeout = "3s" } })
    }
  }
}
