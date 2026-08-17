#!/bin/sh
set -eu

. /etc/vm/environment
: "${BMC_MAC:?BMC_MAC is required}"
: "${BMC_MACHINE_ROLE:?BMC_MACHINE_ROLE is required}"
: "${BMC_INSTANCE_INDEX:?BMC_INSTANCE_INDEX is required}"
: "${NICO_BMC_IMAGE:?NICO_BMC_IMAGE is required}"

interface_for_mac() {
  wanted=$(printf '%s' "$1" | tr 'A-F' 'a-f')
  for address_file in /sys/class/net/*/address; do
    [ "$(cat "$address_file")" = "$wanted" ] || continue
    basename "$(dirname "$address_file")"
    return 0
  done
  return 1
}

interface=$(interface_for_mac "$BMC_MAC") || {
  echo "BMC interface with MAC $BMC_MAC was not found" >&2
  exit 1
}
cat >/etc/netplan/90-vm-nico-bmc.yaml <<EOF
network:
  version: 2
  ethernets:
    $interface:
      dhcp4: true
      dhcp-identifier: mac
EOF
# NICo deliberately expects no vendor-class identifier from the Generic AMI
# host BMC profile, but a BlueField DPU BMC identifies itself with the same
# NVIDIA/BF/BMC option 60 used by the production DHCP client. Add a networkd
# drop-in to Netplan's generated unit instead of replacing its link matching.
if [ "$BMC_MACHINE_ROLE" = dpu ]; then
  install -d -m 0755 "/etc/systemd/network/10-netplan-$interface.network.d"
  cat >"/etc/systemd/network/10-netplan-$interface.network.d/10-nico-bmc.conf" <<'EOF'
[DHCPv4]
VendorClassIdentifier=NVIDIA/BF/BMC
EOF
fi
netplan apply
systemctl enable --now vm-nico-bmc.service
