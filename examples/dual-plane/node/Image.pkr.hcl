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

source "qemu" "node" {
  iso_url          = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  iso_checksum     = "sha256:9dc7c5363c0146a08ba0c9aa834d82c2c6dfbb1c471ad9a2f0aba1189e21be05"
  disk_image       = true
  accelerator      = "kvm"
  headless         = true
  format           = "qcow2"
  disk_size        = "8G"
  output_directory = "output/node"
  vm_name          = "node.qcow2"
  memory           = 1024
  cpus             = 1

  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "15m"
  shutdown_command     = "sudo shutdown -P now"

  cd_label = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-dual-plane-image\nlocal-hostname: dual-node\n"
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
  sources = ["source.qemu.node"]

  provisioner "file" {
    destination = "/tmp/90-dual-plane.yaml"
    content     = <<-NETPLAN
      network:
        version: 2
        ethernets:
          node1admin:
            match: {macaddress: "02:00:00:80:00:11"}
            set-name: admin0
            addresses: [10.80.0.11/24]
          node1data:
            match: {macaddress: "02:00:00:81:00:11"}
            set-name: dataplane0
            addresses: [10.81.0.11/24]
            mtu: 1400
          node2admin:
            match: {macaddress: "02:00:00:80:00:12"}
            set-name: admin0
            addresses: [10.80.0.12/24]
          node2data:
            match: {macaddress: "02:00:00:81:00:12"}
            set-name: dataplane0
            addresses: [10.81.0.12/24]
            mtu: 1400
    NETPLAN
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
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y socat",
      "sudo install -m 0644 /tmp/90-dual-plane.yaml /etc/netplan/90-dual-plane.yaml",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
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
      "vm.disk_path"  = "output/node/node.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "1"
      "vm.memory_mib" = "1024"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", attempts = 60, interval = "2s", timeout = "3s" } })
    }
  }
}
