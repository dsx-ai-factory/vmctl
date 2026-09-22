#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
fixture=$(mktemp -d /tmp/nico-native-hbn-test.XXXXXXXX)
trap 'rm -r -- "$fixture"' EXIT
source "$example_dir/hbn-observations.sh"
NICO_LOCAL_HOST_COUNT=2
nodes=$(jq -n '{items:[range(5;7) | {status:{
  conditions:[{type:"Ready",status:"True"}],
  addresses:[{type:"InternalIP",address:("192.168.50." + tostring)}]}}]}')
jq -e --argjson count 2 -f "$example_dir/dpu/routable-nodes.jq" <<< "$nodes" >/dev/null
for invalid in nat duplicate missing notready; do
  bad=$(jq --arg invalid "$invalid" '
    if $invalid == "nat" then (.items[].status.addresses[0].address) = "10.0.2.15"
    elif $invalid == "duplicate" then (.items[].status.addresses[0].address) = "192.168.50.5"
    elif $invalid == "missing" then .items[0].status.addresses = []
    else .items[0].status.conditions[0].status = "False" end' <<< "$nodes")
  if jq -e --argjson count 2 -f "$example_dir/dpu/routable-nodes.jq" <<< "$bad" >/dev/null; then
    echo "invalid DPU node addresses/readiness accepted: $invalid" >&2; exit 1
  fi
done
service=$(jq -n '{spec:{internalTrafficPolicy:"Local",selector:{"app.kubernetes.io/name":"hbn"},ports:[{port:8765,targetPort:8765,protocol:"TCP"}]}}')
jq -e -f "$example_dir/dpu/native-hbn-service.jq" <<< "$service" >/dev/null
if jq '.spec.internalTrafficPolicy="Cluster"' <<< "$service" |
    jq -e -f "$example_dir/dpu/native-hbn-service.jq" >/dev/null; then
  echo 'native NVUE could configure another DPU through a load-balanced Service' >&2; exit 1
fi
jq -n '{machines:[]}' | jq -e --argjson count 2 --argjson allow_empty true -f "$example_dir/dpu/native-stack.jq" >/dev/null
if jq -n '{machines:[]}' | jq -e --argjson count 2 --argjson allow_empty false -f "$example_dir/dpu/native-stack.jq" >/dev/null; then
  echo 'provisioning accepted an absent native stack' >&2; exit 1
fi
native_stack=$(jq -n '{machines:([
  range(1;3) | tostring as $n | {name:("nico-local-dpf-dpu-" + $n),nics:[
    {slot:1,network_name:("nico-local-dpf-uplink-" + $n)},
    {slot:2,network_name:("nico-local-dpf-uplink-" + $n + "b")}]}
] + [{name:"nico-local-dpf-tor",nics:[range(1;3) | tostring as $n | "", "b" |
  {network_name:("nico-local-dpf-uplink-" + $n + .)}]}])}')
jq -e --argjson count 2 --argjson allow_empty false -f "$example_dir/dpu/native-stack.jq" <<< "$native_stack" >/dev/null
if jq '.machines[0].nics[0].network_name="nico-local-dpf-fabric"' <<< "$native_stack" |
    jq -e --argjson count 2 --argjson allow_empty true -f "$example_dir/dpu/native-stack.jq" >/dev/null; then
  echo 'old shared-fabric stack passed native preflight' >&2; exit 1
fi
if jq '(.machines[] | select(.name == "nico-local-dpf-dpu-2").nics) |= map(select(.slot != 2))' <<< "$native_stack" |
    jq -e --argjson count 2 --argjson allow_empty false -f "$example_dir/dpu/native-stack.jq" >/dev/null; then
  echo 'missing second DPU uplink passed native preflight' >&2; exit 1
fi
hbn_bgp_established <<< '{"p0_if":{"state":"established"},"p1_if":{"state":"established"}}'
[[ $(hbn_tenant_vrf <<< '[{"master":"vpc_100"}]') == vpc_100 ]]
[[ $(hbn_l3_vnis <<< '{"evpn":{"vni":{"100001":{}}}}') == 100001 ]]
[[ $(hbn_tenant_address_prefix 10.123.0. <<< '[{"addr_info":[{"scope":"global","local":"169.254.169.253","prefixlen":30},{"scope":"global","local":"10.123.0.0","prefixlen":31}]}]') == 10.123.0.0/31 ]]
for addresses in '[]' '[{"addr_info":[]}]' \
  '[{"addr_info":[{"scope":"global","local":"169.254.169.253","prefixlen":30}]}]' \
  '[{"addr_info":[{"scope":"global","local":"10.123.0.0","prefixlen":31},{"scope":"global","local":"10.123.0.2","prefixlen":31}]}]'; do
  if hbn_tenant_address_prefix 10.123.0. <<< "$addresses" >/dev/null 2>&1; then
    echo 'missing or ambiguous tenant prefix was accepted' >&2; exit 1
  fi
done
hbn_route_present 10.123.0.2/31 true <<< '[{"dst":"10.123.0.2/31","protocol":"bgp"}]'
hbn_route_present 10.123.0.2/31 false <<< '[]'
for missing in '{}' '{"p0_if":{"state":"idle"}}' \
  '{"p0_if":{"state":"established"}}' \
  '{"p0_if":{"state":"established"},"p1_if":{"state":"idle"}}'; do
  if hbn_bgp_established <<< "$missing"; then
    echo 'absent/down BGP was reported established' >&2; exit 1
  fi
done
for wrong in '[]' '[{"dst":"10.123.0.2/31","protocol":"static"}]' '[{"dst":"10.123.0.0/31","protocol":"bgp"}]'; do
  if hbn_route_present 10.123.0.2/31 true <<< "$wrong"; then
    echo 'missing remote BGP route was reported present' >&2; exit 1
  fi
done
bgp=$(jq -n '["dpu1","dpu2","dpu1b","dpu2b"] | map({key:.,value:{state:"Established"}}) | from_entries | {ipv4Unicast:{peers:.},l2VpnEvpn:{peers:.}}')
fabric_bgp_established <<< "$bgp"
fabric_preserves_next_hop dpu1 <<< '{"dpu1":{"addressFamilyInfo":{"l2VpnEvpn":{"unchangedNextHopPropogatedToNbr":true}}}}'
if fabric_preserves_next_hop dpu1 <<< '{"dpu1":{"addressFamilyInfo":{"ipv4Unicast":{"unchangedNextHopPropogatedToNbr":true}}}}'; then
  echo 'IPv4 policy was mistaken for EVPN next-hop preservation' >&2; exit 1
fi
if jq '.l2VpnEvpn.peers.dpu2.state = "Idle"' <<< "$bgp" | fabric_bgp_established; then
  echo 'fabric verification ignored a failed EVPN peer' >&2; exit 1
fi
if jq '.l2VpnEvpn.peers.dpu2b.state = "Idle"' <<< "$bgp" | fabric_bgp_established; then
  echo 'fabric verification ignored a failed second uplink' >&2; exit 1
fi
if jq 'del(.ipv4Unicast.peers.dpu2b)' <<< "$bgp" | fabric_bgp_established; then
  echo 'fabric verification ignored an absent second uplink' >&2; exit 1
fi

# Select the full native inventory, even while an obsolete newer DaemonSet is
# still draining. A 16-SF single-port workload must never win selection.
daemonsets=$(jq -cn '
  (["p0_if","p1_if","pf0hpf_if"] + [range(0;14) | "pf0vf\(.)_if"] | map({interface:.})) as $networks |
  {metadata:{name:"native",creationTimestamp:"2026-09-10T10:00:00Z"},spec:{template:{
    metadata:{annotations:{"k8s.v1.cni.cncf.io/networks":($networks|tojson)}},
    spec:{containers:[{name:"doca-hbn",resources:{requests:{"nvidia.com/bf_sf":"17"}}}]}
  }}} as $native |
  {items:[$native, ($native | .metadata.name="legacy" |
    .metadata.creationTimestamp="2026-09-10T11:00:00Z" |
    .spec.template.spec.containers[0].resources.requests["nvidia.com/bf_sf"]="16" |
    .spec.template.metadata.annotations["k8s.v1.cni.cncf.io/networks"] =
      ($networks|map(select(.interface != "p1_if"))|tojson))]}')
[[ $(jq -r -f "$example_dir/dpu/native-hbn-daemonset.jq" <<<"$daemonsets" | jq -r '.metadata.name') == native ]]
# The upstream HBN-only suite uses the same native hardware adapters with
# four SFs. Recognize its render without replacing its chart or topology.
upstream=$(jq '
  .items |= map(select(.metadata.name == "native") |
    .metadata.name = "upstream-hbn" |
    .spec.template.spec.containers[0].resources.requests["nvidia.com/bf_sf"] = "4" |
    .spec.template.metadata.annotations["k8s.v1.cni.cncf.io/networks"] =
      ((["p0_if","p1_if","pf0vf3_if","pf1vf3_if"] | map({interface:.})) +
       (["ip_lo","ip_pf0vf3","ip_pf1vf3"] | map({name:"iprequest",interface:.})) | tojson))' <<<"$daemonsets")
[[ $(jq -r -f "$example_dir/dpu/native-hbn-daemonset.jq" <<<"$upstream" | jq -r '.metadata.name') == upstream-hbn ]]
if jq '.items[0].spec.template.spec.containers[0].resources.requests["nvidia.com/bf_sf"] = "17"' <<<"$upstream" |
    jq -e -f "$example_dir/dpu/native-hbn-daemonset.jq" >/dev/null; then
  echo 'Inconsistent upstream HBN hardware inventory was accepted' >&2; exit 1
fi
# DPF retains its readiness gate on the DaemonSet and removes it only from
# eligible Pods. Selection must recognize, but never strip, that annotation.
gated=$(jq '.items |= map(if .metadata.name == "native" then
  .spec.template.metadata.annotations["k8s.v1.cni.cncf.io/networks"] |=
    (fromjson | [{name:"invalid-network",namespace:"invalid-namespace",interface:"invalid-interface"}] + . | tojson)
  else . end)' <<<"$daemonsets")
selected=$(jq -c -f "$example_dir/dpu/native-hbn-daemonset.jq" <<<"$gated")
[[ $(jq -r '.metadata.name' <<<"$selected") == native ]]
jq -e '.spec.template.metadata.annotations["k8s.v1.cni.cncf.io/networks"] | fromjson |
  any(.[]; .name == "invalid-network" and .namespace == "invalid-namespace")' <<<"$selected" >/dev/null
if jq '.items |= map(select(.metadata.name == "legacy"))' <<<"$daemonsets" |
    jq -e -f "$example_dir/dpu/native-hbn-daemonset.jq" >/dev/null; then
  echo 'Legacy single-port HBN was selected for native provisioning' >&2; exit 1
fi

# The source is Argo's chart render, not the already-overridden live spec.
jq -n '{metadata:{annotations:{"kubectl.kubernetes.io/last-applied-configuration":
  ({spec:{template:{spec:{containers:[{name:"nico-dpu-agent",env:[
    {name:"NVUE_HTTPS_ADDRESS",value:"hbn.dpf-operator-system.svc.cluster.local:8765"},
    {name:"NVUE_USERNAME",value:"carbide"},
    {name:"NVUE_PASSWORD",valueFrom:{secretKeyRef:{name:"hbn-user-password",key:"password"}}},
    {name:"UNRELATED",value:"keep"}
  ]}]}}}} | tojson)}}}' > "$fixture/agent.json"
jq -f "$example_dir/dpu/native-agent-env.jq" "$fixture/agent.json" |
  jq -e 'length == 3 and any(.[]; .name == "NVUE_PASSWORD" and .value == null and .valueFrom.secretKeyRef.name == "hbn-user-password") and
    any(.[]; .name == "NVUE_HTTPS_ADDRESS" and .valueFrom == null)' >/dev/null
for bad in missing shim password; do
  jq --arg bad "$bad" '
    .metadata.annotations["kubectl.kubernetes.io/last-applied-configuration"] |=
    (fromjson | .spec.template.spec.containers[0].env |=
      (if $bad == "missing" then []
       elif $bad == "shim" then map(if .name == "NVUE_HTTPS_ADDRESS" then .value = "127.0.0.1:8765" else . end)
       else map(if .name == "NVUE_PASSWORD" then .value = "inline-password" else . end) end) | tojson)' \
    "$fixture/agent.json" > "$fixture/bad.json"
  if jq -f "$example_dir/dpu/native-agent-env.jq" "$fixture/bad.json" > /dev/null 2>&1; then
    echo "invalid native HBN environment was accepted: $bad" >&2
    exit 1
  fi
done

cp "$example_dir/tests/dpf-lifecycle/hbn-supervisor.conf" "$fixture/supervisor.conf"
sh "$example_dir/src/hbn-chart/files/configure-supervisor.sh" "$fixture/supervisor.conf"
python3 - "$fixture/supervisor.conf" <<'PY'
import configparser
import sys
config = configparser.ConfigParser(interpolation=None)
with open(sys.argv[1]) as stream:
    config.read_file(stream)
assert config['program: nvued']['command'] == '/usr/bin/python3 /usr/sbin/nvued --daemon'
assert config['program: unrelated']['command'] == 'unrelated --daemon'
assert not config['program: nl2doca'].getboolean('autostart')
assert not config['program: nl2doca'].getboolean('autorestart')
assert config['program: nl2doca']['stderr_logfile'] == '/var/log/hbn/supervisor/%(program_name)s_stderr.log'
assert config['program: nl2doca-reload']['command'] == '/usr/bin/supervisorctl stop nl2doca'
assert not config['program: nl2doca-reload'].getboolean('autostart')
assert config['program: decrypt-user-add']['command'] == '/usr/bin/current-user-setup'
assert not config['program: decrypt-user-add'].getboolean('autostart')
PY
mkdir "$fixture/apparmor"
printf '%s\n' 'include if exists <local/bgpd>' > "$fixture/apparmor/bgpd"
printf '%s\n' '#include <local/usr.sbin.rsyslogd>' > "$fixture/apparmor/usr.sbin.rsyslogd"
mkdir "$fixture/apparmor/local"
printf '%s\n' '# Existing local policy.' > "$fixture/apparmor/local/usr.sbin.rsyslogd"
sh "$example_dir/dpu/configure-hbn-apparmor.sh" "$fixture/apparmor"
sh "$example_dir/dpu/configure-hbn-apparmor.sh" "$fixture/apparmor"
[[ $(grep -Fc 'signal (receive) peer=unconfined,' "$fixture/apparmor/local/bgpd") == 1 ]]
[[ $(grep -Fc 'signal (receive) peer=runc,' "$fixture/apparmor/local/bgpd") == 1 ]]
rsyslog_override="$fixture/apparmor/local/usr.sbin.rsyslogd"
grep -Fqx '# Existing local policy.' "$rsyslog_override"
[[ $(grep -Fxc 'include if exists <local/nico-hbn-logrotate>' "$rsyslog_override") == 1 ]]
rsyslog_override="$fixture/apparmor/local/nico-hbn-logrotate"
[[ $(grep -Fc '/usr/sbin/rotate_now Cx -> hbn-logrotate,' "$rsyslog_override") == 1 ]]
[[ $(grep -Fc 'profile hbn-logrotate {' "$rsyslog_override") == 1 ]]
grep -Fq 'signal (receive) set=(hup) peer=rsyslogd//hbn-logrotate,' "$rsyslog_override"
grep -Fq 'signal (send) set=(hup) peer=rsyslogd,' "$rsyslog_override"
grep -Fq 'signal (receive) set=(term) peer=runc,' "$rsyslog_override"
grep -Fq '/etc/logrotate.d/nvued rk,' "$rsyslog_override"
grep -Fq '/dev/log rw,' "$rsyslog_override"
if grep -Eq '(^|[[:space:]])[uU]x([[:space:],]|$)' "$rsyslog_override"; then
  echo 'HBN log rotation must remain confined' >&2; exit 1
fi
printf '%s\n' 'unexpected profile' > "$fixture/apparmor/usr.sbin.rsyslogd"
if sh "$example_dir/dpu/configure-hbn-apparmor.sh" "$fixture/apparmor" >/dev/null 2>&1; then
  echo 'missing rsyslog local AppArmor include was accepted' >&2
  exit 1
fi
printf '%s\n' '#include <local/usr.sbin.rsyslogd>' > "$fixture/apparmor/usr.sbin.rsyslogd"
printf '%s\n' 'unexpected profile' > "$fixture/apparmor/staticd"
if sh "$example_dir/dpu/configure-hbn-apparmor.sh" "$fixture/apparmor" >/dev/null 2>&1; then
  echo 'missing local AppArmor include was accepted' >&2
  exit 1
fi

dpf_first_boot=$(sed -n '/content     = <<-SCRIPT/,/^    SCRIPT$/p' "$example_dir/dpu/Image.pkr.hcl")
if grep -Eq 'NVUE_PASSWORD|nico-vxlan|DPU_FABRIC_PEER_IPS|enable --now nico-hardware-shim' <<< "$dpf_first_boot"; then
  echo 'DPF first boot still activates synthetic tenant routing' >&2
  exit 1
fi
grep -Fq 'disable --now nico-hardware-shim.service' <<< "$dpf_first_boot"
for number in 1 2; do
  grep -Fqx " neighbor dpu$number interface peer-group DPUS" "$example_dir/fabric/frr.conf"
done
grep -Fqx '  neighbor DPUS attribute-unchanged next-hop' "$example_dir/fabric/frr.conf"
if grep -Eq '^  (retain route-target|neighbor DPUS next-hop-unchanged)' "$example_dir/fabric/frr.conf"; then
  echo 'fabric config contains non-FRR EVPN commands' >&2; exit 1
fi
grep -Fq 'timeout = "30s", interval = "3s", attempts = 100' "$example_dir/fabric/Image.pkr.hcl"
grep -Fq 'sudo vtysh -C -f /etc/frr/frr.conf' "$example_dir/fabric/Image.pkr.hcl"
grep -Fq 'library/tor-arm64:latest' "$example_dir/fabric/Image.pkr.hcl"
grep -Fq 'library/tor-amd64:latest' "$example_dir/fabric/Image.pkr.hcl"
grep -Fq 'library/tor-${NICO_LOCAL_IMAGE_ARCH}:latest' "$example_dir/prepare.sh"
if grep -Eq 'apt-get.*install.*frr' "$example_dir/fabric/Image.pkr.hcl"; then
  echo 'example fabric reinstalls FRR instead of inheriting its library parent' >&2; exit 1
fi
grep -Fqx 'vtysh -C -f /etc/frr/frr.conf' "$example_dir/fabric/first-boot.sh"
echo 'Native HBN credentials, software-mode prerequisites, and fabric wiring passed.'
