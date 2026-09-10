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
  vm_from = "library/dpu:latest"
}

variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}

variable "nico_scout_binary" {
  type = string
}

variable "nico_local_devlink_binary" { type = string }
variable "nico_local_firmware_media_binary" { type = string }
variable "nico_local_hardware_init_binary" { type = string }
variable "nico_local_host_link_binary" { type = string }
variable "nico_local_mlxconfig_binary" { type = string }
variable "nico_local_mlxdevm_binary" { type = string }
variable "nico_local_mlxfwreset_binary" { type = string }
variable "nico_local_mlnx_sf_binary" { type = string }
variable "nico_local_mlxprivhost_binary" { type = string }
variable "nico_local_nvue_binary" { type = string }
variable "nico_local_hbn_ip_binary" { type = string }
variable "nico_local_platform_detect_binary" { type = string }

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
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  qemu_binary          = "qemu-system-aarch64"
  accelerator          = var.vm_accelerator
  machine_type         = "virt"
  cpu_model            = var.vm_cpu_model
  efi_boot             = true
  efi_firmware_code    = "/usr/share/AAVMF/AAVMF_CODE.fd"
  efi_firmware_vars    = "/usr/share/AAVMF/AAVMF_VARS.fd"
  efi_drop_efivars     = true
  qemuargs             = [["-serial", "file:/tmp/vm-nico-local-dpf-dpu-serial.log"]]
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_size            = "16G"
  output_directory     = "output/dpu"
  vm_name              = "dpu.qcow2"
  memory               = 4096
  cpus                 = 4
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "30m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-dpu\nlocal-hostname: dpu\n"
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
    destination = "/tmp/nico-local-defaults"
    content     = <<-ENVIRONMENT
      DPU_CONTROL_MODE='dpf'
      NICO_CORE_API='https://carbide-api.forge:1079'
    ENVIRONMENT
  }

  provisioner "file" {
    destination = "/tmp/vm-first-boot"
    content     = <<-SCRIPT
      #!/bin/sh
      set -eu
      trap 'printf "%s\n" "VM-BEHAVIORAL-DPU/1 ERROR" >/dev/console' EXIT
      . /etc/vm/nico-local-defaults
      . /etc/vm/environment

      DPU_BRIDGE=$${DPU_BRIDGE:-br-fabric}
      DPU_MTU=$${DPU_MTU:-1500}
      DPU_CONTROL_MODE=$${DPU_CONTROL_MODE:-nico-dpu-agent}

      case "$DPU_BRIDGE" in
        *[!A-Za-z0-9_.-]*|'') echo "invalid DPU_BRIDGE" >&2; exit 1 ;;
      esac
      case "$DPU_MTU" in
        *[!0-9]*|'') echo "invalid DPU_MTU" >&2; exit 1 ;;
      esac

      . /usr/local/libexec/vm-interface-discovery
      . /usr/local/libexec/vm-machine-interface-id

      rename_interface() {
        current=$1
        target=$2
        [ "$current" = "$target" ] && return 0
        ip link set dev "$current" down
        ip link set dev "$current" name "$target"
      }

      append_environment() {
        while [ "$#" -gt 0 ]; do
          name=$1
          value=$2
          shift 2
          case "$value" in
            *[!A-Za-z0-9_./,:=@-]*)
              echo "unsafe value for $name" >&2
              exit 1
              ;;
          esac
          printf '%s=%s\n' "$name" "$value"
        done >>/etc/vm/environment
        chmod 0600 /etc/vm/environment
      }

      admin_interface=$(interface_for_pci_slot 00:03.0) || {
        echo "DPU admin interface was not found in PCI slot 3" >&2
        exit 1
      }
      fabric_interface=$(interface_for_pci_slot 00:04.0) || {
        echo "DPU fabric interface was not found in PCI slot 4" >&2
        exit 1
      }
      host_interface=$(interface_for_pci_slot 00:07.0) || {
        echo "DPU host interface was not found in PCI slot 7" >&2
        exit 1
      }
      DPU_ADMIN_MAC=$(cat "/sys/class/net/$admin_interface/address")
      DPU_FABRIC_MAC=$(cat "/sys/class/net/$fabric_interface/address")
      DPU_HOST_MAC=$(cat "/sys/class/net/$host_interface/address")
      DPU_SERIAL=$(cat /sys/class/dmi/id/product_serial)

      if [ "$DPU_CONTROL_MODE" = dpf ]; then
        DPU_SECOND_UPLINK_MAC=$(secondary_fabric_mac "$DPU_FACTORY_MAC")
        second_fabric_interface=$(interface_for_mac "$DPU_SECOND_UPLINK_MAC") || {
          echo "DPU second fabric interface was not found by its configured MAC" >&2
          exit 1
        }
      fi

      rename_interface "$host_interface" host0
      rename_interface "$fabric_interface" fabric0

      systemctl start openvswitch-switch
      ip link set dev host0 up
      ip link set dev fabric0 up

      case "$DPU_CONTROL_MODE" in
        standalone)
          ovs-vsctl --may-exist add-br "$DPU_BRIDGE"
          ovs-vsctl set bridge "$DPU_BRIDGE" fail_mode=standalone stp_enable=false
          ovs-vsctl --may-exist add-port "$DPU_BRIDGE" host0
          ovs-vsctl --may-exist add-port "$DPU_BRIDGE" fabric0
          ovs-vsctl set interface host0 mtu_request="$DPU_MTU"
          ovs-vsctl set interface fabric0 mtu_request="$DPU_MTU"
          ip link set dev "$DPU_BRIDGE" up
          ;;
        dpf)
          : "$${NICO_DPF_REGISTRY:?NICO_DPF_REGISTRY is required in DPF mode}"
          : "$${NICO_SITE_ADMIN_PREFIX:?NICO_SITE_ADMIN_PREFIX is required in DPF mode}"
          : "$${NICO_SITE_BMC_GATEWAY:?NICO_SITE_BMC_GATEWAY is required in DPF mode}"
          : "$${DPU_FACTORY_MAC:?DPU_FACTORY_MAC is required in DPF mode}"
          : "$${NICO_CORE_API:?NICO_CORE_API is required in DPF mode}"
          : "$${NICO_PXE_URL:?NICO_PXE_URL is required in DPF mode}"
          case "$NICO_DPF_REGISTRY" in
            *[!A-Za-z0-9.:-]*|'') echo "invalid NICO_DPF_REGISTRY" >&2; exit 1 ;;
          esac
          rename_interface "$admin_interface" oob_net0
          rename_interface fabric0 p0
          rename_interface "$second_fabric_interface" p1
          ip link set dev oob_net0 up
          ip link set dev p0 up
          ip link set dev p1 up
          # systemd reads its EnvironmentFile, not this shell's local variables.
          # Publish the SMBIOS serial before hardware-init models the PCI VPD.
          append_environment DPU_SERIAL "$DPU_SERIAL"
          systemctl restart nico-local-hardware-init.service
          # p0 is a transparent wire to HBN's p0_if SF, not a host VTEP.
          # Native HBN/FRR own loopbacks, BGP, routing, and VXLAN encapsulation.
          ip address flush dev p0
          ip link set dev p0 mtu 9216
          ip address flush dev p1
          ip link set dev p1 mtu 9216
          cat >/etc/systemd/network/00-vm-nico-admin.link <<EOF
      [Match]
      MACAddress=$DPU_ADMIN_MAC

      [Link]
      Name=oob_net0
      EOF
          cat >/etc/systemd/network/00-vm-nico-fabric.link <<EOF
      [Match]
      MACAddress=$DPU_FABRIC_MAC

      [Link]
      Name=p0
      EOF
          cat >/etc/systemd/network/00-vm-nico-fabric-secondary.link <<EOF
      [Match]
      MACAddress=$DPU_SECOND_UPLINK_MAC

      [Link]
      Name=p1
      EOF
          cat >/etc/systemd/network/00-vm-nico-host.link <<EOF
      [Match]
      MACAddress=$DPU_HOST_MAC

      [Link]
      Name=host0
      EOF
          cat >/etc/systemd/network/00-vm-nico-fabric.network <<EOF
      [Match]
      Name=p0 p1

      [Network]
      DHCP=no
      LinkLocalAddressing=no
      IPv6AcceptRA=no

      [Link]
      MTUBytes=9216
      EOF
          cat >/etc/systemd/network/01-vm-nico-admin.network <<EOF
      [Match]
      Name=oob_net0

      [Network]
      DHCP=ipv4
      KeepConfiguration=yes

      [DHCPv4]
      ClientIdentifier=mac
      UseRoutes=no

      [Route]
      Destination=10.96.0.0/12
      Scope=link
      Metric=1024

      [Route]
      Destination=$NICO_SITE_ADMIN_PREFIX
      Gateway=$NICO_SITE_BMC_GATEWAY
      Metric=1024
      EOF
          systemctl restart systemd-networkd
          /usr/local/libexec/nico-local-configure-kubelet-node-ip
          install -d -m 0755 "/etc/containerd/certs.d/$NICO_DPF_REGISTRY"
          cat >"/etc/containerd/certs.d/$NICO_DPF_REGISTRY/hosts.toml" <<EOF
      server = "http://$NICO_DPF_REGISTRY"

      [host."http://$NICO_DPF_REGISTRY"]
        capabilities = ["pull", "resolve"]
        skip_verify = true
      EOF
          install -d -m 0755 /etc/containerd/conf.d
          cat >/etc/containerd/conf.d/20-nico-local-registry.toml <<'EOF'
      version = 3

      [plugins.'io.containerd.cri.v1.images'.registry]
        config_path = '/etc/containerd/certs.d'
      EOF
          systemctl restart containerd.service
          if [ -z "$${DPU_MACHINE_INTERFACE_ID:-}" ]; then
            DPU_MACHINE_INTERFACE_ID=$(
              curl --fail --silent --show-error \
                --retry 12 --retry-all-errors --retry-delay 2 --connect-timeout 5 \
                "$${NICO_PXE_URL%/}/api/v0/cloud-init/user-data" |
                nico_machine_interface_id_from_user_data
            ) || {
              echo "DPU machine interface ID could not be resolved from NICo" >&2
              exit 1
            }
          fi
          append_environment \
            DPU_HOST_MAC "$DPU_HOST_MAC" \
            DPU_ADMIN_MAC "$DPU_ADMIN_MAC" \
            DPU_FACTORY_MAC "$DPU_FACTORY_MAC" \
            DPU_FABRIC_MAC "$DPU_FABRIC_MAC" \
            DPU_SECOND_UPLINK_MAC "$DPU_SECOND_UPLINK_MAC" \
            DPU_CONTROL_MODE "$DPU_CONTROL_MODE" \
            DPU_MACHINE_INTERFACE_ID "$DPU_MACHINE_INTERFACE_ID" \
            NICO_CORE_API "$NICO_CORE_API" \
            NICO_DPF_REGISTRY "$NICO_DPF_REGISTRY" \
            NICO_PXE_URL "$NICO_PXE_URL" \
            NICO_SITE_ADMIN_PREFIX "$NICO_SITE_ADMIN_PREFIX" \
            NICO_SITE_BMC_GATEWAY "$NICO_SITE_BMC_GATEWAY"
          install -d -m 0755 /etc/forge
          cat >/etc/forge/config.toml <<EOF
      [machine]
      interface-id = "$DPU_MACHINE_INTERFACE_ID"
      EOF
          systemctl enable --now nico-local-host-link.service
          systemctl disable --now nico-hardware-shim.service
          /usr/local/libexec/run-nico-dpu-scout
          ;;
        nico-dpu-agent)
          NVUE_USERNAME=$${NVUE_USERNAME:-carbide}
          NVUE_PASSWORD=$${NVUE_PASSWORD:-nico-local-nvue}
          : "$${DPU_FABRIC_ADDRESS:?DPU_FABRIC_ADDRESS is required in agent mode}"
          : "$${DPU_FABRIC_PEER_IPS:?DPU_FABRIC_PEER_IPS is required in agent mode}"
          : "$${DPU_HOST_PEER_MAC:?DPU_HOST_PEER_MAC is required in agent mode}"
          : "$${DPU_FABRIC_GATEWAY:?DPU_FABRIC_GATEWAY is required in agent mode}"
          : "$${DPU_ADMIN_CIDR:?DPU_ADMIN_CIDR is required in agent mode}"
          : "$${DPU_ADMIN_GATEWAY:?DPU_ADMIN_GATEWAY is required in agent mode}"
          : "$${DPU_ADMIN_MAC:?DPU_ADMIN_MAC is required in agent mode}"
          : "$${DPU_FACTORY_MAC:?DPU_FACTORY_MAC is required in agent mode}"
          : "$${NICO_CORE_API:?NICO_CORE_API is required in agent mode}"
          : "$${NICO_CORE_DNS_ADDRESS:?NICO_CORE_DNS_ADDRESS is required in agent mode}"
          : "$${NICO_NTP_DNS_ADDRESSES:?NICO_NTP_DNS_ADDRESSES is required in agent mode}"
          : "$${NICO_PXE_URL:?NICO_PXE_URL is required in agent mode}"
          : "$${NICO_PXE_DNS_ADDRESS:?NICO_PXE_DNS_ADDRESS is required in agent mode}"
          : "$${NICO_DNS_ADDRESSES:?NICO_DNS_ADDRESSES is required in agent mode}"
          : "$${NICO_DPU_AGENT_IMAGE:?NICO_DPU_AGENT_IMAGE is required in agent mode}"
          : "$${NICO_DHCP_SERVER_IMAGE:?NICO_DHCP_SERVER_IMAGE is required in agent mode}"
          : "$${NVUE_USERNAME:?NVUE_USERNAME is required in agent mode}"
          : "$${NVUE_PASSWORD:?NVUE_PASSWORD is required in agent mode}"
          install -d -m 0700 /etc/nico-hardware-shim
          openssl req -x509 -newkey rsa:2048 -nodes -days 30 \
            -subj /CN=nico-hardware-shim \
            -keyout /etc/nico-hardware-shim/tls.key \
            -out /etc/nico-hardware-shim/tls.crt >/dev/null 2>&1
          chmod 0600 /etc/nico-hardware-shim/tls.key
          agent_registry=$${NICO_DPU_AGENT_IMAGE%%/*}
          case "$agent_registry" in
            *.*|*:*|localhost)
              printf '%s\n' '[[registry]]' "location = \"$agent_registry\"" 'insecure = true' \
                >/etc/containers/registries.conf.d/vm-nico-agent.conf
              ;;
          esac
          rename_interface "$admin_interface" admin0
          ip link set dev admin0 up
          fabric_address=$DPU_FABRIC_ADDRESS
          case "$fabric_address" in
            */*) ;;
            *) echo "DPU_FABRIC_ADDRESS must include a prefix length" >&2; exit 1 ;;
          esac
          ip address flush dev fabric0
          ip address add "$fabric_address" dev fabric0
          cat >/etc/systemd/network/00-vm-nico-admin.link <<EOF
      [Match]
      MACAddress=$DPU_ADMIN_MAC

      [Link]
      Name=admin0
      EOF
          cat >/etc/systemd/network/00-vm-nico-fabric.link <<EOF
      [Match]
      MACAddress=$DPU_FABRIC_MAC

      [Link]
      Name=fabric0
      EOF
          cat >/etc/systemd/network/00-vm-nico-host.link <<EOF
      [Match]
      MACAddress=$DPU_HOST_MAC

      [Link]
      Name=host0
      EOF
          cat >/etc/systemd/network/00-vm-nico-fabric.network <<EOF
      [Match]
      Name=fabric0

      [Network]
      Address=$fabric_address
      Gateway=$DPU_FABRIC_GATEWAY
      EOF
          cat >/etc/systemd/network/01-vm-nico-admin.network <<'EOF'
      [Match]
      Name=admin0

      [Network]
      DHCP=ipv4
      KeepConfiguration=yes

      [DHCPv4]
      ClientIdentifier=mac
      UseRoutes=no
      EOF
          systemctl restart systemd-networkd
          if [ -z "$${DPU_MACHINE_INTERFACE_ID:-}" ]; then
            DPU_MACHINE_INTERFACE_ID=$(
              curl --fail --silent --show-error \
                --retry 12 --retry-all-errors --retry-delay 2 --connect-timeout 5 \
                "$${NICO_PXE_URL%/}/api/v0/cloud-init/user-data" |
                nico_machine_interface_id_from_user_data
            ) || {
              echo "DPU machine interface ID could not be resolved from NICo" >&2
              exit 1
            }
          fi
          grep -q '[[:space:]]carbide-api\.forge\([[:space:]]\|$\)' /etc/hosts ||
            printf '%s %s\n' "$NICO_CORE_DNS_ADDRESS" 'carbide-api.forge nico-api.lab.nico' >>/etc/hosts
          grep -q '[[:space:]]carbide-pxe\.forge\([[:space:]]\|$\)' /etc/hosts ||
            printf '%s %s\n' "$NICO_PXE_DNS_ADDRESS" 'carbide-pxe.forge carbide-pxe' >>/etc/hosts
          if ! grep -q '[[:space:]]carbide-ntp\.forge\([[:space:]]\|$\)' /etc/hosts; then
            for ntp_address in $(printf '%s' "$${NICO_NTP_DNS_ADDRESSES:-}" | tr ',' ' '); do
              printf '%s %s\n' "$ntp_address" carbide-ntp.forge >>/etc/hosts
            done
          fi
          ovs-vsctl --if-exists del-br "$DPU_BRIDGE"
          ovs-vsctl --if-exists del-br br-vpc
          export DPU_FABRIC_IP=$${fabric_address%/*}
          append_environment \
            DPU_HOST_MAC "$DPU_HOST_MAC" \
            DPU_SERIAL "$DPU_SERIAL" \
            DPU_ADMIN_MAC "$DPU_ADMIN_MAC" \
            DPU_FACTORY_MAC "$DPU_FACTORY_MAC" \
            DPU_FABRIC_MAC "$DPU_FABRIC_MAC" \
            DPU_FABRIC_ADDRESS "$DPU_FABRIC_ADDRESS" \
            DPU_FABRIC_PEER_IPS "$DPU_FABRIC_PEER_IPS" \
            DPU_HOST_PEER_MAC "$DPU_HOST_PEER_MAC" \
            DPU_CONTROL_MODE "$DPU_CONTROL_MODE" \
            DPU_ADMIN_CIDR "$DPU_ADMIN_CIDR" \
            DPU_ADMIN_GATEWAY "$DPU_ADMIN_GATEWAY" \
            DPU_FABRIC_GATEWAY "$DPU_FABRIC_GATEWAY" \
            DPU_FABRIC_IP "$DPU_FABRIC_IP" \
            DPU_MACHINE_INTERFACE_ID "$DPU_MACHINE_INTERFACE_ID" \
            NICO_CORE_API "$NICO_CORE_API" \
            NICO_CORE_DNS_ADDRESS "$NICO_CORE_DNS_ADDRESS" \
            NICO_NTP_DNS_ADDRESSES "$NICO_NTP_DNS_ADDRESSES" \
            NICO_PXE_URL "$NICO_PXE_URL" \
            NICO_PXE_DNS_ADDRESS "$NICO_PXE_DNS_ADDRESS" \
            NICO_DNS_ADDRESSES "$NICO_DNS_ADDRESSES" \
            NICO_DPU_AGENT_IMAGE "$NICO_DPU_AGENT_IMAGE" \
            NICO_DHCP_SERVER_IMAGE "$NICO_DHCP_SERVER_IMAGE" \
            NVUE_USERNAME "$NVUE_USERNAME" \
            NVUE_PASSWORD "$NVUE_PASSWORD"
          cat >/opt/forge/config.toml <<EOF
      [forge-system]
      api-server = "$NICO_CORE_API"
      root-ca = "/opt/forge/forge_root.pem"
      client-cert = "/opt/forge/machine_cert.pem"
      client-key = "/opt/forge/machine_cert.key"

      [machine]
      interface-id = "$DPU_MACHINE_INTERFACE_ID"
      is-fake-dpu = false

      [hbn]
      root-dir = "/var/lib/hbn"
      skip-reload = true

      [period]
      main-loop-active-secs = 2
      main-loop-idle-secs = 5
      network-config-fetch-secs = 2
      version-check-secs = 600
      inventory-update-secs = 3600
      EOF
          systemctl enable --now nico-local-host-link.service nico-hardware-shim.service vm-nico-dhcp-server.service vm-nico-dpu-scout.service vm-nico-dpu-agent.service
          ;;
        *)
          echo "unsupported DPU_CONTROL_MODE: $DPU_CONTROL_MODE" >&2
          exit 1
          ;;
      esac

      : > /run/vm-behavioral-dpu-ready
      printf "%s\n" "VM-BEHAVIORAL-DPU/1 READY" >/dev/console
      trap - EXIT
    SCRIPT
  }

  provisioner "file" {
    source      = "interface-discovery.sh"
    destination = "/tmp/vm-interface-discovery"
  }

  provisioner "file" {
    source      = "machine-interface-id.sh"
    destination = "/tmp/vm-machine-interface-id"
  }

  provisioner "file" {
    source      = var.nico_scout_binary
    destination = "/tmp/forge-scout"
  }

  provisioner "file" {
    source      = "run-scout.sh"
    destination = "/tmp/run-nico-dpu-scout"
  }

  provisioner "file" {
    source      = "prepare-containers.sh"
    destination = "/tmp/prepare-nico-dpu-containers"
  }

  provisioner "file" {
    source      = "configure-container-pull-policy.sh"
    destination = "/tmp/configure-nico-dpu-container-pull-policy"
  }

  provisioner "file" {
    source      = "configure-kubelet-node-ip.sh"
    destination = "/tmp/configure-nico-local-kubelet-node-ip"
  }

  provisioner "file" {
    source      = "10-nico-local-runtime-dns.conf"
    destination = "/tmp/10-nico-local-runtime-dns.conf"
  }

  provisioner "file" {
    source      = "00-vm-nico-host.network"
    destination = "/tmp/00-vm-nico-host.network"
  }

  provisioner "file" {
    source      = "vm-nico-dpu-scout.service"
    destination = "/tmp/vm-nico-dpu-scout.service"
  }

  provisioner "file" {
    source      = "vm-nico-dpu-agent-scout.conf"
    destination = "/tmp/vm-nico-dpu-agent-scout.conf"
  }

  provisioner "file" {
    source      = "install-kubernetes.sh"
    destination = "/tmp/install-nico-local-kubernetes"
  }

  provisioner "file" {
    source      = "install-doca-openvswitch.sh"
    destination = "/tmp/install-nico-local-doca-openvswitch"
  }

  provisioner "file" {
    source      = "10-flannel.conflist"
    destination = "/tmp/10-flannel.conflist"
  }

  provisioner "file" {
    source      = "nico-local-dpf.modules.conf"
    destination = "/tmp/nico-local-dpf.modules.conf"
  }

  provisioner "file" {
    source      = var.nico_local_firmware_media_binary
    destination = "/tmp/nico-local-dpf-media-seed"
  }

  provisioner "file" {
    source      = "nico-local-dpf-media-seed.service"
    destination = "/tmp/nico-local-dpf-media-seed.service"
  }

  provisioner "file" {
    source      = var.nico_local_devlink_binary
    destination = "/tmp/nico-local-devlink"
  }

  provisioner "file" {
    source      = var.nico_local_hardware_init_binary
    destination = "/tmp/nico-local-hardware-init"
  }

  provisioner "file" {
    source      = var.nico_local_host_link_binary
    destination = "/tmp/nico-local-host-link"
  }

  provisioner "file" {
    source      = var.nico_local_mlxconfig_binary
    destination = "/tmp/nico-local-mlxconfig"
  }

  provisioner "file" {
    source      = var.nico_local_mlxdevm_binary
    destination = "/tmp/nico-local-mlxdevm"
  }

  provisioner "file" {
    source      = var.nico_local_mlxfwreset_binary
    destination = "/tmp/nico-local-mlxfwreset"
  }

  provisioner "file" {
    source      = var.nico_local_mlnx_sf_binary
    destination = "/tmp/nico-local-mlnx-sf"
  }

  provisioner "file" {
    source      = var.nico_local_mlxprivhost_binary
    destination = "/tmp/nico-local-mlxprivhost"
  }

  provisioner "file" {
    source      = var.nico_local_nvue_binary
    destination = "/tmp/nico-local-nvue"
  }

  provisioner "file" {
    source      = var.nico_local_hbn_ip_binary
    destination = "/tmp/nico-local-hbn-ip"
  }

  provisioner "file" {
    source      = var.nico_local_platform_detect_binary
    destination = "/tmp/nico-local-platform-detect"
  }

  provisioner "file" {
    source      = "configure-hbn-apparmor.sh"
    destination = "/tmp/configure-hbn-apparmor"
  }

  provisioner "file" {
    source      = "nico-local-hardware-init.service"
    destination = "/tmp/nico-local-hardware-init.service"
  }

  provisioner "file" {
    source      = "nico-local-host-link.service"
    destination = "/tmp/nico-local-host-link.service"
  }

  provisioner "file" {
    source      = "01-nico-local-debug.conf"
    destination = "/tmp/01-nico-local-debug.conf"
  }

  provisioner "file" {
    source      = "nico-local-dpf.tmpfiles.conf"
    destination = "/tmp/nico-local-dpf.tmpfiles.conf"
  }

  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "sudo rm -f /etc/netplan/50-cloud-init.yaml",
      "sudo systemctl mask systemd-networkd-wait-online.service",
      "sudo install -d -m 0755 /usr/local/libexec /usr/local/sbin /opt/mellanox/iproute2/sbin /etc/vm /opt/forge /data /var/lib/hbn /etc/systemd/network/10-netplan-runtime.network.d /etc/systemd/system/vm-nico-dpu-agent.service.d",
      "sudo install -m 0644 /tmp/nico-local-defaults /etc/vm/nico-local-defaults",
      "sudo install -m 0644 /tmp/00-vm-nico-host.network /etc/systemd/network/00-vm-nico-host.network",
      "sudo install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot",
      "sudo install -m 0644 /tmp/vm-interface-discovery /usr/local/libexec/vm-interface-discovery",
      "sudo install -m 0644 /tmp/vm-machine-interface-id /usr/local/libexec/vm-machine-interface-id",
      "sudo install -m 0755 /tmp/forge-scout /opt/forge/forge-scout",
      "sudo install -m 0755 /tmp/run-nico-dpu-scout /usr/local/libexec/run-nico-dpu-scout",
      "sudo install -m 0755 /tmp/prepare-nico-dpu-containers /usr/local/libexec/prepare-nico-dpu-containers",
      "sudo install -m 0644 /tmp/vm-nico-dpu-scout.service /etc/systemd/system/vm-nico-dpu-scout.service",
      "sudo install -m 0644 /tmp/vm-nico-dpu-agent-scout.conf /etc/systemd/system/vm-nico-dpu-agent.service.d/10-scout.conf",
      "sudo chmod 0755 /tmp/install-nico-local-kubernetes",
      "sudo NICO_LOCAL_KUBERNETES_MINOR=v1.34 /tmp/install-nico-local-kubernetes",
      "sudo chmod 0755 /tmp/install-nico-local-doca-openvswitch",
      "sudo /tmp/install-nico-local-doca-openvswitch",
      "sudo install -d -m 0755 /etc/cni/net.d",
      "sudo install -m 0644 /tmp/10-flannel.conflist /etc/cni/net.d/10-flannel.conflist",
      "sudo install -m 0644 /tmp/nico-local-dpf.modules.conf /etc/modules-load.d/nico-local-dpf.conf",
      "sudo install -m 0644 /tmp/nico-local-dpf.tmpfiles.conf /etc/tmpfiles.d/nico-local-dpf.conf",
      "sudo install -m 0755 /tmp/nico-local-dpf-media-seed /usr/local/libexec/nico-local-dpf-media-seed",
      "sudo install -m 0644 /tmp/nico-local-dpf-media-seed.service /etc/systemd/system/nico-local-dpf-media-seed.service",
      "sudo install -m 0755 /tmp/nico-local-devlink /usr/local/sbin/devlink",
      "sudo install -m 0755 /tmp/nico-local-hardware-init /usr/local/libexec/nico-local-hardware-init",
      "sudo install -m 0755 /tmp/nico-local-host-link /usr/local/libexec/nico-local-host-link",
      "sudo install -m 0755 /tmp/nico-local-mlxconfig /usr/local/sbin/mlxconfig",
      "sudo install -m 0755 /tmp/nico-local-mlxdevm /opt/mellanox/iproute2/sbin/mlxdevm",
      "sudo install -m 0755 /tmp/nico-local-mlxfwreset /usr/local/sbin/mlxfwreset",
      "sudo install -m 0755 /tmp/nico-local-mlnx-sf /sbin/mlnx-sf",
      "sudo install -m 0755 /tmp/nico-local-mlxprivhost /usr/local/sbin/mlxprivhost",
      "sudo install -m 0755 /tmp/nico-local-nvue /usr/local/bin/nico-hardware-shim",
      "sudo install -m 0755 /tmp/nico-local-hbn-ip /usr/local/libexec/nico-local-hbn-ip",
      "sudo install -m 0755 /tmp/nico-local-platform-detect /usr/local/libexec/nico-local-platform-detect",
      "sudo sh /tmp/configure-hbn-apparmor",
      "sudo install -m 0644 /tmp/nico-local-hardware-init.service /etc/systemd/system/nico-local-hardware-init.service",
      "sudo install -m 0644 /tmp/nico-local-host-link.service /etc/systemd/system/nico-local-host-link.service",
      "sudo install -m 0644 /tmp/01-nico-local-debug.conf /etc/ssh/sshd_config.d/01-nico-local-debug.conf",
      "sudo usermod --password '$6$nico-local$xo3fngUjtfH1By4rOXECl3eVlIFd49XBnm.Qc7C8RsVgshrKLJLFwbfttzDR7Pf.sj/3oDG8c0msYdILHp/a/0' vm",
      "sudo systemctl enable nico-local-hardware-init.service",
      "sudo systemctl enable nico-local-dpf-media-seed.service",
      "sudo chmod 0755 /tmp/configure-nico-dpu-container-pull-policy",
      "sudo /tmp/configure-nico-dpu-container-pull-policy /etc/systemd/system/vm-nico-dpu-agent.service /etc/systemd/system/vm-nico-dhcp-server.service",
      "sudo install -m 0755 /tmp/configure-nico-local-kubelet-node-ip /usr/local/libexec/nico-local-configure-kubelet-node-ip",
      "sudo install -m 0644 /tmp/10-nico-local-runtime-dns.conf /etc/systemd/network/10-netplan-runtime.network.d/10-nico-local-dns.conf",
      "sudo install -d -m 0700 /opt/forge",
      "sudo install -d -m 0755 /etc/containers/registries.conf.d",
      "sudo ln -sfn /run/systemd/resolve/resolv.conf /etc/resolv.conf",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }

}

locals {
  vm_format     = "qcow2"
  vm_arch       = "aarch64"
  vm_cpus       = "4"
  vm_memory_mib = "8192"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["sh", "-ceu", "systemctl is-active --quiet containerd.service; systemctl is-active --quiet nico-local-host-link.service; systemctl is-active --quiet nico-local-dpf-media-seed.service; ip -4 -o address show dev oob_net0 scope global | grep -q ."], attempts = 100, interval = "2s", timeout = "3s" } })
}
