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
  iso_url              = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  iso_checksum         = "sha256:9dc7c5363c0146a08ba0c9aa834d82c2c6dfbb1c471ad9a2f0aba1189e21be05"
  disk_image           = true
  accelerator          = "kvm"
  headless             = true
  format               = "qcow2"
  disk_size            = "4G"
  output_directory     = "output/node"
  vm_name              = "node.qcow2"
  memory               = 1024
  cpus                 = 1
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-cross-node-dhcp\nlocal-hostname: cross-node-dhcp\n"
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
    destination = "/tmp/vm-first-boot"
    content     = <<-SCRIPT
      #!/bin/sh
      set -eu
      trap 'printf "%s\n" "VM-CROSS-NODE-DHCP/1 ERROR" >/dev/ttyS0' EXIT
      . /etc/vm/environment
      : "$${DHCP_ROLE:?DHCP_ROLE must be server or client}"
      interface=$(ip -o link show | awk -F': ' '$2 != "lo" {sub(/@.*/, "", $2); print $2; exit}')
      [ -n "$interface" ] || { echo "no Ethernet interface found" >&2; exit 1; }
      rm -f /etc/netplan/50-cloud-init.yaml
      case "$DHCP_ROLE" in
        server)
          server=$${DHCP_SERVER_ADDRESS:-10.88.0.1/24}
          range_start=$${DHCP_RANGE_START:-10.88.0.100}
          range_end=$${DHCP_RANGE_END:-10.88.0.199}
          cat > /etc/netplan/90-cross-node-dhcp.yaml <<NETPLAN
      network:
        version: 2
        ethernets:
          $interface:
            addresses: [$server]
      NETPLAN
          cat > /etc/dnsmasq.d/cross-node.conf <<DNSMASQ
      interface=$interface
      bind-interfaces
      dhcp-authoritative
      dhcp-range=$range_start,$range_end,255.255.255.0,10m
      DNSMASQ
          netplan apply
          systemctl restart dnsmasq
          ;;
        client)
          cat > /etc/netplan/90-cross-node-dhcp.yaml <<NETPLAN
      network:
        version: 2
        ethernets:
          $interface:
            dhcp4: true
      NETPLAN
          rm -f /etc/dnsmasq.d/cross-node.conf
          systemctl stop dnsmasq
          netplan apply
          for attempt in $(seq 1 60); do
            ip -4 -o address show dev "$interface" scope global | grep -q . && break
            sleep 1
          done
          ip -4 -o address show dev "$interface" scope global | grep -q .
          ;;
        *)
          echo "DHCP_ROLE must be server or client" >&2
          exit 1
          ;;
      esac
      printf "%s\n" "VM-CROSS-NODE-DHCP/1 READY $DHCP_ROLE" >/dev/ttyS0
      trap - EXIT
    SCRIPT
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
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "sudo install -d -m 0755 /usr/local/libexec",
      "sudo install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot",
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
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", attempts = 90, interval = "2s", timeout = "3s" } })
    }
  }
}
