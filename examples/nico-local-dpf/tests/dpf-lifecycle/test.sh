#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
service=$example_dir/dpu/nico-local-dpf-media-seed.service
debug_sshd=$example_dir/dpu/01-nico-local-debug.conf
image_recipe=$example_dir/dpu/Image.pkr.hcl
kubelet_node_ip=$example_dir/dpu/configure-kubelet-node-ip.sh
flannel_conflist=$example_dir/dpu/10-flannel.conflist
modules_load=$example_dir/dpu/nico-local-dpf.modules.conf
hardware_init_service=$example_dir/dpu/nico-local-hardware-init.service
install_kubernetes=$example_dir/dpu/install-kubernetes.sh
install_doca_openvswitch=$example_dir/dpu/install-doca-openvswitch.sh
runtime_dns_dropin=$example_dir/dpu/10-nico-local-runtime-dns.conf
verify_dpf=$example_dir/verify-dpf.sh
relay_manifest=$repo_root/library/nico/lab/k8s/dhcp-relay-dpf.yaml
dpf_services_recipe=$repo_root/library/nico/images/arm64-services.Dockerfile

(cd "$repo_root" && go test ./examples/nico-local-dpf/src/firmware-media)
grep -Fq 'variable "nico_local_firmware_media_binary"' \
  "$image_recipe"
grep -Fq 'source      = var.nico_local_firmware_media_binary' \
  "$image_recipe"
test ! -e "$example_dir/dpu/dpf-media-seed.sh"
awk '/^FROM runtime AS dpf-runtime$/,/^FROM dpf-runtime AS fmds$/' \
  "$dpf_services_recipe" | grep -Fq 'iproute2'

grep -Fq 'Before=cloud-init-local.service' "$service"
grep -Fq 'RequiredBy=cloud-init-local.service' "$service"
grep -Fq 'DefaultDependencies=no' "$service"
grep -Fq 'RestrictAddressFamilies=AF_UNIX' "$service"
grep -Fq 'systemctl restart nico-local-hardware-init.service' "$image_recipe"
grep -Fq 'source      = "configure-kubelet-node-ip.sh"' "$image_recipe"
grep -Fq '/usr/local/libexec/nico-local-configure-kubelet-node-ip' "$image_recipe"
grep -Fq 'Destination=10.96.0.0/12' "$image_recipe"
test "$(grep -Fc 'KeepConfiguration=yes' "$image_recipe")" -eq 2
grep -Fq ': "$${NICO_SITE_ADMIN_PREFIX:?NICO_SITE_ADMIN_PREFIX is required in DPF mode}"' "$image_recipe"
grep -Fq ': "$${NICO_SITE_BMC_GATEWAY:?NICO_SITE_BMC_GATEWAY is required in DPF mode}"' "$image_recipe"
grep -Fq ': "$${DPU_FACTORY_MAC:?DPU_FACTORY_MAC is required in DPF mode}"' "$image_recipe"
grep -Fq ': "$${NICO_CORE_API:?NICO_CORE_API is required in DPF mode}"' "$image_recipe"
grep -Fq ': "$${NICO_PXE_URL:?NICO_PXE_URL is required in DPF mode}"' "$image_recipe"
grep -Fq 'Destination=$NICO_SITE_ADMIN_PREFIX' "$image_recipe"
grep -Fq 'Gateway=$NICO_SITE_BMC_GATEWAY' "$image_recipe"
grep -Fq 'nico_machine_interface_id_from_user_data' "$image_recipe"
grep -Fq '/usr/local/libexec/run-nico-dpu-scout' "$image_recipe"
grep -Fq 'interface-id = "$DPU_MACHINE_INTERFACE_ID"' "$image_recipe"
grep -Fq 'EnvironmentFile=-/etc/vm/environment' "$hardware_init_service"
grep -Fq 'ExecStartPost=/sbin/mlnx-sf --restore' "$hardware_init_service"
test "$(grep -Fc 'NICO_SITE_ADMIN_PREFIX:' "$example_dir/vm.yaml")" -eq 4
test "$(grep -Fc 'NICO_SITE_BMC_GATEWAY:' "$example_dir/vm.yaml")" -eq 4
test "$(grep -Fc 'DPU_FACTORY_MAC:' "$example_dir/vm.yaml")" -eq 3
test "$(grep -Fxc '        value: https://carbide-api.forge.' "$example_dir/vm.yaml")" -eq 3
test "$(grep -Fc 'value: http://192.168.50.201:8080' "$example_dir/vm.yaml")" -eq 4
grep -Fq 'add: [NET_ADMIN, NET_BIND_SERVICE, NET_RAW]' "$relay_manifest"
grep -A2 '^  strategy:' "$relay_manifest" | grep -Fq 'type: Recreate'
grep -Fq 'command: [/nico-local-dhcp-relay]' "$relay_manifest"
grep -Fq 'name: enable-ipv4-forwarding' "$relay_manifest"
grep -A5 'name: enable-ipv4-forwarding' "$relay_manifest" | grep -Fq 'privileged: true'
grep -Fq 'source      = "10-flannel.conflist"' "$image_recipe"
grep -Fq '/etc/cni/net.d/10-flannel.conflist' "$image_recipe"
grep -Fq 'source      = "nico-local-dpf.modules.conf"' "$image_recipe"
grep -Fq '/etc/modules-load.d/nico-local-dpf.conf' "$image_recipe"
grep -Fqx 'fwctl' "$modules_load"
grep -Fqx 'mlx5_fwctl' "$modules_load"
grep -Fqx 'rdma_rxe' "$modules_load"
jq -e '
  .name == "cbr0" and
  .plugins[0].type == "flannel" and
  .plugins[0].delegate.hairpinMode == true and
  .plugins[0].delegate.isDefaultGateway == true and
  .plugins[1].type == "portmap" and
  .plugins[1].capabilities.portMappings == true
' "$flannel_conflist" >/dev/null
if grep -Eq '^After=.*local-fs.target' "$service"; then
  echo 'DPU media consumer cannot depend on local-fs.target before cloud-init-local' >&2
  exit 1
fi

grep -Fq 'PasswordAuthentication yes' "$debug_sshd"
grep -Fq 'PermitRootLogin no' "$debug_sshd"
grep -Fq 'source      = "01-nico-local-debug.conf"' "$image_recipe"
grep -Fq '/etc/ssh/sshd_config.d/01-nico-local-debug.conf' "$image_recipe"
grep -Fq "sudo usermod --password '\$6\$nico-local\$" "$image_recipe"

if rg -n \
    'skip-dpu-provisioning|host_kube patch dpu[[:space:]]|join-dpf-cluster|create-dpf-join-data|kubeadm join|vm shell.*dpu' \
    "$example_dir/provision-dpf.sh"; then
  echo "DPF watcher must not provision or enter a DPU guest" >&2
  exit 1
fi
grep -Fq 'wait_for_dpu_node "$dpu"' "$example_dir/provision-dpf.sh"
bash "$example_dir/tests/daemonset-selection/test.sh"
grep -Fq 'dpu_kube get "node/$dpu" -o name' "$example_dir/provision-dpf.sh"
grep -Fq "'.status.phase // empty'" "$example_dir/provision-dpf.sh"
grep -Fq 'configure_virtual_hardware_consumers' "$example_dir/provision-dpf.sh"
grep -Fq 'configure_virtual_host_interface' "$example_dir/provision-dpf.sh"
bash "$example_dir/tests/host-link-owner/test.sh"
bash "$example_dir/tests/dpf-owner-topology/test.sh"
grep -Fq 'configure_flannel_interface' "$example_dir/provision-dpf.sh"
bash "$example_dir/tests/dpf-flannel/test.sh"
grep -Fq '"--iface=oob_net0"' "$example_dir/provision-dpf.sh"
grep -Fq '"name":"host-sys","mountPath":"/sys","mountPropagation":"HostToContainer"' \
  "$example_dir/provision-dpf.sh"
grep -Fq '"hostPath":{"path":"/sys","type":"Directory"}' \
  "$example_dir/provision-dpf.sh"
grep -Fq 'configure_dpu_agent_networking' "$example_dir/provision-dpf.sh"
bash "$example_dir/tests/normal-discovery/test.sh"
# normal-discovery executes the renderer and verifies the native pod network
# and DNS policy. Do not assert the removed host-network override as source text.
if grep -Fq 'patch secret hbn-user-password' "$example_dir/provision-dpf.sh"; then
  echo "DPF provisioning must preserve HBN's generated credential" >&2
  exit 1
fi
grep -Fq 'dpu/native-agent-env.jq' \
  "$example_dir/provision-dpf.sh"
grep -Fq 'systemctl enable --now nico-local-host-link.service' "$image_recipe"
grep -Fq 'systemctl disable --now nico-hardware-shim.service' "$image_recipe"
grep -Fq 'DPU_HOST_PEER_MAC' "$image_recipe"
grep -Fq 'source      = var.nico_local_host_link_binary' "$image_recipe"
grep -Fq 'ExecStart=/usr/local/libexec/nico-local-host-link' \
  "$example_dir/dpu/nico-local-host-link.service"
grep -Fq 'Type=oneshot' "$example_dir/dpu/nico-local-host-link.service"
grep -Fq 'assert_native_hbn' "$example_dir/verify-tenant.sh"
grep -Fq 'assert_learned_route' "$example_dir/verify-tenant.sh"
grep -Fq "ss -H -ltn 'sport = :18080'" "$example_dir/verify-tenant.sh"
grep -Fq -- '--retry-all-errors' "$example_dir/verify-tenant.sh"
dpf_first_boot=$(sed -n '/^        dpf)/,/^          ;;/p' "$image_recipe")
printf '%s\n' "$dpf_first_boot" | awk '
  /append_environment DPU_SERIAL "\$DPU_SERIAL"/ { serial_line = NR }
  /systemctl restart nico-local-hardware-init.service/ {
    if (!serial_line || serial_line >= NR) exit 1
    checked = 1
  }
  END { if (!checked) exit 1 }
'
printf '%s\n' "$dpf_first_boot" | grep -Fq 'systemctl disable --now nico-hardware-shim.service'
if grep -Fq 'path:"/etc/forge",type:"Directory"' "$example_dir/provision-dpf.sh"; then
  echo 'DPU agent must not receive an example-owned machine identity mount' >&2
  exit 1
fi
grep -Fq 'configure_virtual_network_attachments' \
  "$example_dir/provision-dpf.sh"
grep -Fq 'configure-ovs-cni.sh' "$example_dir/provision-dpf.sh"
if rg -n '\.interface_type = "system"|dpu_kube patch "network-attachment-definition/' "$example_dir/provision-dpf.sh"; then
  echo 'DPF network definitions must remain owned by DPF; the CNI adapts modeled hardware' >&2
  exit 1
fi
grep -Fq 'configure_hbn_host_namespace' "$example_dir/provision-dpf.sh"
if rg -n 'configure_service_networks|filter-service-networks|filter-hbn-networks' \
    "$example_dir/provision-dpf.sh"; then
  echo 'DPF pod-IPAM must own the invalid-network gate; do not filter generated annotations' >&2
  exit 1
fi
grep -Fq 'configure-dpf-topology.sh' "$example_dir/provision-dpf.sh"
grep -Fq '.spec.hostPID = true' "$example_dir/provision-dpf.sh"
grep -Fq 'rollout status "daemonset/$daemonset"' \
  "$example_dir/provision-dpf.sh"
grep -Fq -- '--from-literal="configure.sh=$hbn_supervisor_config"' \
  "$example_dir/provision-dpf.sh"
if grep -Fq -- '--from-file="configure.sh=' "$example_dir/provision-dpf.sh"; then
  echo "HBN supervisor config must cross the guest kubectl boundary by value" >&2
  exit 1
fi
test ! -e "$example_dir/dpu/filter-hbn-networks.sh"
test ! -e "$example_dir/dpu/filter-hbn-startup.sh"
filtered_service_networks=$(printf '%s\n' \
  '[{"name":"invalid-network","namespace":"invalid-namespace","interface":"invalid-interface"},{"name":"mybrsfc-dhcp","namespace":"dpf-operator-system","interface":"p0_if"}]' |
  "$example_dir/dpu/filter-service-networks.sh")
[ "$filtered_service_networks" = \
  '[{"name":"invalid-network","namespace":"invalid-namespace","interface":"invalid-interface"},{"name":"mybrsfc-dhcp","namespace":"dpf-operator-system","interface":"p0_if"}]' ]
if printf '%s\n' \
    '[{"name":"invalid-network","namespace":"real-namespace"}]' |
    "$example_dir/dpu/filter-service-networks.sh" |
    jq -e 'length != 1' >/dev/null; then
  echo 'service filtering must preserve DPF network annotations' >&2
  exit 1
fi
if grep -Fq 'disable_application_self_heal "$cluster-multus"' "$example_dir/provision-dpf.sh"; then
  echo 'The modeled CNI must not disable Multus reconciliation' >&2
  exit 1
fi
if grep -Eq 'disable_application_self_heal|"selfHeal":false' "$example_dir/provision-dpf.sh"; then
  echo 'Hardware adaptation must not disable native Argo reconciliation' >&2
  exit 1
fi
bash "$example_dir/tests/hbn-reconciliation/test.sh"
if grep -Fq 'del-port p1' "$example_dir/provision-dpf.sh"; then
  echo 'HBN initialization must preserve the second physical uplink' >&2
  exit 1
fi
grep -Fq 'set interface p0 mtu_request=9216 -- set interface p1 mtu_request=9216' \
  "$example_dir/provision-dpf.sh"
grep -Fq '$container.name == "hbn-sidecar"' \
  "$example_dir/provision-dpf.sh"
if grep -Fq 'automountServiceAccountToken:false' "$example_dir/provision-dpf.sh"; then
  echo 'The LLDP mountpoint must not be worked around by disabling native service-account projection' >&2
  exit 1
fi
grep -Fq '[.items[].spec.dpus.bfb // empty] | unique' "$verify_dpf"
grep -Fq '(.spec.overrides.paused // false) == true' "$verify_dpf"
grep -Fq 'deployment/dpuservice-controller-manager' "$verify_dpf"
grep -Fq 'DPF service reconciliation controller is not fully available' \
  "$verify_dpf"
grep -Fq 'DPF service credentials are not Ready with unexpired tokens' \
  "$verify_dpf"
if grep -Fq 'if length == 1 then .[0].metadata.name else empty end' \
    "$verify_dpf"; then
  echo 'DPF verification must select the BFB referenced by the deployment' >&2
  exit 1
fi
grep -Eq '^[[:space:]]+lldpd[[:space:]]+\\$' "$install_kubernetes"
install_kubernetes_confold_count=$(
  grep -Fc 'apt-get -o Dpkg::Options::=--force-confold install' \
    "$install_kubernetes"
)
[ "$install_kubernetes_confold_count" -eq 2 ]
grep -Fq 'source      = "install-doca-openvswitch.sh"' "$image_recipe"
grep -Fq 'sudo /tmp/install-nico-local-doca-openvswitch' "$image_recipe"
grep -Fq 'doca-openvswitch-switch_3.4.0040-1.2604086_arm64.deb' \
  "$install_doca_openvswitch"
grep -Fq '29f523274788bf349a7275460de917254c781e63cfe2e389aeb3bc1888587dcc' \
  "$install_doca_openvswitch"
grep -Fq -- '--retry 6 --retry-all-errors --retry-delay 2' \
  "$install_doca_openvswitch"
grep -Fq "dpkg-query -W -f='\${Version}'" "$install_doca_openvswitch"
grep -Fqx '[DHCP]' "$runtime_dns_dropin"
grep -Fqx 'UseDNS=false' "$runtime_dns_dropin"
grep -Fq 'source      = "10-nico-local-runtime-dns.conf"' "$image_recipe"
grep -Fq 'destination = "/tmp/10-nico-local-runtime-dns.conf"' "$image_recipe"
grep -Fq '/etc/systemd/network/10-netplan-runtime.network.d/10-nico-local-dns.conf' \
  "$image_recipe"
grep -Fq 'ln -sfn /run/systemd/resolve/resolv.conf /etc/resolv.conf' \
  "$image_recipe"

fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
cp "$test_dir/hbn-supervisor.conf" "$fixture/supervisord.conf"
sh "$example_dir/dpu/configure-hbn-supervisor.sh" "$fixture/supervisord.conf"
grep -Fqx 'command = /usr/bin/python3 /usr/sbin/nvued' "$fixture/supervisord.conf"
grep -Fqx 'command = unrelated --daemon' "$fixture/supervisord.conf"
cp "$fixture/supervisord.conf" "$fixture/expected.conf"
sh "$example_dir/dpu/configure-hbn-supervisor.sh" "$fixture/supervisord.conf"
cmp "$fixture/expected.conf" "$fixture/supervisord.conf"
cat >"$fixture/ip" <<'EOF'
#!/bin/sh
set -eu
[ "$*" = '-4 -o address show dev oob_net0 scope global' ]
printf '%s\n' '5: oob_net0 inet 192.168.50.5/24 brd 192.168.50.255 scope global oob_net0'
EOF
chmod +x "$fixture/ip"
NICO_LOCAL_IP_COMMAND=$fixture/ip \
NICO_LOCAL_DPU_KUBELET_DEFAULTS=$fixture/kubelet-defaults \
NICO_LOCAL_DPU_KUBELET_NODE_IP_ATTEMPTS=1 \
  sh "$kubelet_node_ip" >/dev/null
grep -Fqx 'KUBELET_EXTRA_ARGS=--node-ip=192.168.50.5' \
  "$fixture/kubelet-defaults"

bash "$example_dir/tests/bmc-patch-staging/test.sh"

echo 'NICo-local DPF removable media is consumed independently through a strict Go firmware boundary.'
