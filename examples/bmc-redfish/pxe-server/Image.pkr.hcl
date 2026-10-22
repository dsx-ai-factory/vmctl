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

source "qemu" "pxe_server" {
  cpu_model            = var.vm_cpu_model
  iso_url              = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  iso_checksum         = "file:https://cloud-images.ubuntu.com/releases/resolute/release/SHA256SUMS"
  disk_image           = true
  accelerator          = var.vm_accelerator
  headless             = true
  format               = "qcow2"
  disk_size            = "10G"
  output_directory     = "output/pxe-server"
  vm_name              = "pxe-server.qcow2"
  memory               = 2048
  cpus                 = 2
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: bmc-pxe-server\nlocal-hostname: bmc-pxe\n"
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
  sources = ["source.qemu.pxe_server"]

  provisioner "file" {
    source      = "${path.root}/pxe-controller.py"
    destination = "/tmp/pxe-controller.py"
  }
  provisioner "file" {
    destination = "/tmp/90-bmc.yaml"
    content     = <<-NETPLAN
      network:
        version: 2
        ethernets:
          enp0s3:
            addresses: [10.90.0.2/24]
            routes:
              - to: default
                via: 10.90.0.1
    NETPLAN
  }
  provisioner "file" {
    destination = "/tmp/bmc-dnsmasq.conf"
    content     = <<-DNSMASQ
      interface=enp0s3
      bind-interfaces
      dhcp-authoritative
      dhcp-range=set:admin,10.90.0.100,10.90.0.120,255.255.255.0,12h
      dhcp-range=set:dataplane,10.91.0.100,10.91.0.120,255.255.255.0,12h
      dhcp-host=set:admin,02:00:00:00:00:11,10.90.0.11,bmc-bmc-1
      dhcp-host=set:admin,02:00:00:00:00:12,10.90.0.12,bmc-bmc-2
      dhcp-host=set:dataplane,02:00:00:00:00:21,10.91.0.21,bmc-node-1
      dhcp-host=set:dataplane,02:00:00:00:00:22,10.91.0.22,bmc-node-2
      dhcp-option=tag:admin,option:router,10.90.0.1
      dhcp-option=tag:dataplane,option:router,10.91.0.1
      dhcp-option=tag:admin,option:dns-server,10.90.0.1
      dhcp-option=tag:dataplane,option:dns-server,10.91.0.1
      dhcp-boot=boot.ipxe,bmc-pxe,10.90.0.2
      enable-tftp
      tftp-root=/srv/tftp
      port=0
    DNSMASQ
  }
  provisioner "file" {
    destination = "/tmp/boot.ipxe"
    content     = <<-IPXE
      #!ipxe
      dhcp
      chain http://10.90.0.2/boot.ipxe?mac=$${net0/mac:hexhyp}
    IPXE
  }
  provisioner "file" {
    destination = "/tmp/bmc-pxe.service"
    content     = <<-UNIT
      [Unit]
      Description=BMC inventory and Ubuntu PXE controller
      After=network-online.target dnsmasq.service
      Wants=network-online.target
      [Service]
      ExecStart=/usr/local/libexec/bmc-pxe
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
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y dnsmasq socat",
      "sudo install -d -m 0755 /etc/bmc-pxe /usr/local/libexec /srv/http /srv/tftp /var/lib/bmc-pxe/inventory /var/lib/bmc-pxe/stage /mnt/ubuntu-iso",
      "sudo install -m 0755 /tmp/pxe-controller.py /usr/local/libexec/bmc-pxe",
      "printf '%s\\n' '${var.vm_ssh_authorized_key}' | sudo tee /etc/bmc-pxe/authorized-key >/dev/null",
      "sudo install -m 0644 /tmp/90-bmc.yaml /etc/netplan/90-bmc.yaml",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "sudo install -m 0644 /tmp/bmc-dnsmasq.conf /etc/dnsmasq.d/bmc.conf",
      "sudo install -m 0644 /tmp/boot.ipxe /srv/tftp/boot.ipxe",
      "sudo wget -q https://releases.ubuntu.com/26.04/ubuntu-26.04-live-server-amd64.iso -O /srv/http/ubuntu-26.04-live-server-amd64.iso",
      "echo 'dec49008a71f6098d0bcfc822021f4d042d5f2db279e4d75bdd981304f1ca5d9  /srv/http/ubuntu-26.04-live-server-amd64.iso' | sudo sha256sum -c -",
      "sudo mount -o loop,ro /srv/http/ubuntu-26.04-live-server-amd64.iso /mnt/ubuntu-iso",
      "sudo cp /mnt/ubuntu-iso/casper/vmlinuz /mnt/ubuntu-iso/casper/initrd /srv/http/",
      "sudo umount /mnt/ubuntu-iso",
      "sudo install -m 0644 /tmp/bmc-pxe.service /etc/systemd/system/bmc-pxe.service",
      "sudo install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service",
      "sudo systemctl enable dnsmasq.service bmc-pxe.service vm-vsock-ssh.service",
      "sudo cloud-init clean --logs"
    ]
  }
}

locals {
  vm_format     = "qcow2"
  vm_arch       = "x86_64"
  vm_cpus       = "2"
  vm_memory_mib = "2048"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm" } })
}
