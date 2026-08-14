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

source "qemu" "gateway" {
  iso_url          = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  iso_checksum     = "sha256:9dc7c5363c0146a08ba0c9aa834d82c2c6dfbb1c471ad9a2f0aba1189e21be05"
  disk_image       = true
  accelerator      = "kvm"
  headless         = true
  format           = "qcow2"
  disk_size        = "4G"
  output_directory = "output/gateway"
  vm_name          = "gateway.qcow2"
  memory           = 1024
  cpus             = 1

  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"

  cd_label = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-kube-gateway\nlocal-hostname: kube-gateway\n"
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
  sources = ["source.qemu.gateway"]

  provisioner "file" {
    destination = "/tmp/90-vm.yaml"
    content     = <<-NETPLAN
      network:
        version: 2
        ethernets:
          enp0s3:
            addresses: [10.78.0.1/24]
          ens3:
            dhcp4: true
    NETPLAN
  }

  provisioner "file" {
    destination = "/tmp/vm-kube-dhcp.conf"
    content     = <<-DNSMASQ
      interface=enp0s3
      bind-interfaces
      dhcp-authoritative
      dhcp-range=10.78.0.100,10.78.0.199,255.255.255.0,12h
      dhcp-option=option:router,10.78.0.1
      dhcp-option=option:dns-server,10.78.0.1
      no-resolv
      server=10.0.2.3
    DNSMASQ
  }

  provisioner "file" {
    destination = "/tmp/vm-kube-gateway.nft"
    content     = <<-NFT
      table inet vm_kube_gateway {
        chain postrouting {
          type nat hook postrouting priority srcnat; policy accept;
          oifname "ens3" masquerade
        }
      }
    NFT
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
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y dnsmasq nftables socat",
      "sudo install -m 0644 /tmp/90-vm.yaml /etc/netplan/90-vm.yaml",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "echo 'net.ipv4.ip_forward=1' | sudo tee /etc/sysctl.d/90-vm-kube-gateway.conf >/dev/null",
      "sudo install -m 0644 /tmp/vm-kube-dhcp.conf /etc/dnsmasq.d/vm-kubernetes.conf",
      "sudo install -m 0644 /tmp/vm-kube-gateway.nft /etc/nftables.conf",
      "sudo install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service",
      "sudo systemctl enable dnsmasq nftables vm-vsock-ssh.service",
      "sudo cloud-init clean --logs"
    ]
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/gateway/gateway.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "1"
      "vm.memory_mib" = "1024"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm" } })
    }
  }
}
