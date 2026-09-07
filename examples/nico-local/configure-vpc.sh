#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
REST_API=${NICO_LOCAL_REST_API:-}
TOKEN_FILE=${NICO_REST_TOKEN_FILE:--}
control_plane=nico-local-nico
VPC_NAME=${NICO_LOCAL_VPC_NAME:-nico-local-two-hosts}
PREFIX_NAME=${NICO_LOCAL_VPC_PREFIX_NAME:-nico-local-host-network}
PREFIX_LENGTH=${NICO_LOCAL_VPC_PREFIX_LENGTH:-29}
SITE_IP_BLOCK_NAME=${NICO_LOCAL_SITE_IP_BLOCK_NAME:-nico-local-site-network}
SITE_IP_PREFIX=${NICO_LOCAL_SITE_IP_PREFIX:-10.123.0.0}
SITE_IP_PREFIX_LENGTH=${NICO_LOCAL_SITE_IP_PREFIX_LENGTH:-24}
TENANT_IP_PREFIX=${NICO_LOCAL_TENANT_IP_PREFIX:-10.123.0.0}
ALLOCATION_NAME=${NICO_LOCAL_ALLOCATION_NAME:-nico-local-network-allocation}
WAIT_SECONDS=${NICO_LOCAL_VPC_WAIT_SECONDS:-600}
REBOOT_HOSTS=${NICO_LOCAL_VPC_REBOOT_HOSTS:-true}

HOST1_SERIAL=${NICO_LOCAL_HOST1_SERIAL:-020000010004}
HOST2_SERIAL=${NICO_LOCAL_HOST2_SERIAL:-020000020004}
HOST3_SERIAL=${NICO_LOCAL_HOST3_SERIAL:-020000030004}

for command in jq; do
  command -v "$command" >/dev/null 2>&1 || {
    echo "$command is required" >&2
    exit 1
  }
done
[ -x "$VM_BIN" ] || {
  echo "vm binary is missing or not executable: $VM_BIN" >&2
  exit 1
}
case "$REBOOT_HOSTS" in
  true|false) ;;
  *)
    echo "NICO_LOCAL_VPC_REBOOT_HOSTS must be true or false" >&2
    exit 1
    ;;
esac
case "$PREFIX_LENGTH" in
  ''|*[!0-9]*)
    echo "NICO_LOCAL_VPC_PREFIX_LENGTH must be an integer" >&2
    exit 1
    ;;
esac
[ "$PREFIX_LENGTH" -ge 8 ] && [ "$PREFIX_LENGTH" -le 31 ] || {
  echo "NICO_LOCAL_VPC_PREFIX_LENGTH must be between 8 and 31" >&2
  exit 1
}
case "$SITE_IP_PREFIX_LENGTH" in
  ''|*[!0-9]*)
    echo "NICO_LOCAL_SITE_IP_PREFIX_LENGTH must be an integer" >&2
    exit 1
    ;;
esac
[ "$SITE_IP_PREFIX_LENGTH" -ge 8 ] && [ "$SITE_IP_PREFIX_LENGTH" -le 31 ] || {
  echo "NICO_LOCAL_SITE_IP_PREFIX_LENGTH must be between 8 and 31" >&2
  exit 1
}
[ "$SITE_IP_PREFIX_LENGTH" -le "$PREFIX_LENGTH" ] || {
  echo "NICO_LOCAL_SITE_IP_PREFIX_LENGTH cannot exceed NICO_LOCAL_VPC_PREFIX_LENGTH" >&2
  exit 1
}

if [ "$TOKEN_FILE" = - ]; then
  IFS= read -r token || true
else
  [ -f "$TOKEN_FILE" ] || {
    echo "NICo REST token file does not exist: $TOKEN_FILE" >&2
    exit 1
  }
  IFS= read -r token <"$TOKEN_FILE" || true
fi
[ -n "${token:-}" ] || {
  echo "pipe a tenant-admin bearer token on stdin or set NICO_REST_TOKEN_FILE" >&2
  exit 1
}

if [ -z "$REST_API" ]; then
  rest_ip=$(
    "$VM_BIN" shell "$control_plane" -- \
      sudo /snap/bin/microk8s kubectl get service nico-rest-api \
        -n nico-rest -o jsonpath='{.spec.clusterIP}'
  )
  [ -n "$rest_ip" ] && [ "$rest_ip" != None ] || {
    echo "NICo REST service has no cluster IP" >&2
    exit 1
  }
  REST_API="http://$rest_ip:8388/v2/org/ncx/nico"
fi

# Run REST calls inside the control-plane VM, where the ClusterIP is reachable.
# Supply the bearer header through curl's standard-input config so the token
# never appears in the host or guest process arguments. Request payloads
# contain only non-confidential NICo resource definitions.
rest() {
  method=$1
  path=$2
  payload=${3:-}
  if [ -n "$payload" ]; then
    if response=$(printf 'header = "Authorization: Bearer %s"\n' "$token" |
      "$VM_BIN" shell "$control_plane" -- \
      curl --config - --fail-with-body --silent --show-error \
        --request "$method" \
        --header 'Content-Type: application/json' \
        --data "$payload" \
        "$REST_API$path"); then
      printf '%s\n' "$response"
    else
      [ -z "$response" ] || printf '%s\n' "$response" >&2
      return 1
    fi
  else
    if response=$(printf 'header = "Authorization: Bearer %s"\n' "$token" |
      "$VM_BIN" shell "$control_plane" -- \
      curl --config - --fail-with-body --silent --show-error \
        --request "$method" \
        "$REST_API$path"); then
      printf '%s\n' "$response"
    else
      [ -z "$response" ] || printf '%s\n' "$response" >&2
      return 1
    fi
  fi
}

wait_for_status() {
  resource=$1
  id=$2
  name=$3
  deadline=$(( $(date +%s) + WAIT_SECONDS ))
  while :; do
    object=$(rest GET "/$resource/$id")
    status=$(printf '%s\n' "$object" | jq -r '.status // empty')
    case "$status" in
      Ready)
        return 0
        ;;
      Error)
        echo "$name entered Error status" >&2
        printf '%s\n' "$object" |
          jq -r '.statusHistory[0].message // "NICo supplied no error detail"' >&2
        return 1
        ;;
    esac
    [ "$(date +%s)" -lt "$deadline" ] || {
      echo "$name did not become Ready within ${WAIT_SECONDS}s (status: ${status:-unknown})" >&2
      return 1
    }
    sleep 5
  done
}

# In service-account deployments this creates or repairs the provider, tenant,
# and targeted-instance tenant account before the dependent reads below.
service_account=$(rest GET /service-account/current)
service_account_enabled=$(printf '%s\n' "$service_account" |
  jq -r '.enabled // false')
[ "$service_account_enabled" = true ] || {
  echo "NICo REST service-account mode is not enabled for this bearer token" >&2
  exit 1
}

tenant=$(rest GET /tenant/current)
tenant_id=$(printf '%s\n' "$tenant" | jq -er '.id')
targeted=$(printf '%s\n' "$tenant" |
  jq -r '.capabilities.targetedInstanceCreation // empty')
[ "$targeted" != false ] || {
  echo "the current NICo tenant does not allow targeted instance creation" >&2
  exit 1
}

machine_id_for_expected_host() {
  name=$1
  serial=$2
  expected=$(printf '%s\n' "$expected_machines" |
    jq -er --arg name "$name" --arg serial "$serial" \
      '[.[] | select(.chassisSerialNumber == $serial)] |
       if length == 1 and (.[0].name == $name or .[0].name == null)
       then .[0] else empty end') || return 1
  machine_id=$(printf '%s\n' "$expected" | jq -r '.machineId // empty')
  if [ -n "$machine_id" ]; then
    printf '%s\n' "$machine_id"
    return 0
  fi
  bmc_mac=$(printf '%s\n' "$expected" | jq -er '.bmcMacAddress | ascii_downcase')
  printf '%s\n' "$machines" |
    jq -er --arg serial "$serial" --arg bmc "$bmc_mac" \
      '[.[] |
        select(
          .serialNumber == $serial or
          .metadata.dmiData.productSerial == $serial or
          .metadata.dmiData.chassisSerial == $serial or
          ((.metadata.bmcInfo.mac // "") | ascii_downcase) == $bmc
        )] |
       if length == 1 then .[0].id else empty end'
}

report_expected_host_match() {
  serial=$1
  printf '%s\n' "$expected_machines" |
    jq -c --arg serial "$serial" \
      '[.[] | select(.chassisSerialNumber == $serial) |
        {name, chassisSerialNumber, bmcMacAddress, machineId}]' >&2
  printf '%s\n' "$machines" |
    jq -c '[.[] | {
      id, serialNumber, siteId, hwSkuDeviceType,
      productSerial: .metadata.dmiData.productSerial,
      chassisSerial: .metadata.dmiData.chassisSerial,
      bmcMac: .metadata.bmcInfo.mac
    }]' >&2
}

wait_for_expected_hosts() {
  deadline=$(( $(date +%s) + WAIT_SECONDS ))
  announced=false
  while :; do
    if ! expected_machines=$(rest GET '/expected-machine?pageSize=100'); then
      echo "could not refresh NICo Expected Machines while waiting for host discovery" >&2
      return 1
    fi
    if ! machines=$(rest GET '/machine?includeMetadata=true&pageSize=100'); then
      echo "could not refresh NICo machines while waiting for host discovery" >&2
      return 1
    fi

    host1_id=
    host2_id=
    host3_id=
    if resolved=$(machine_id_for_expected_host nico-local-host-1 "$HOST1_SERIAL"); then
      host1_id=$resolved
    fi
    if resolved=$(machine_id_for_expected_host nico-local-host-2 "$HOST2_SERIAL"); then
      host2_id=$resolved
    fi
    if resolved=$(machine_id_for_expected_host nico-local-host-3 "$HOST3_SERIAL"); then
      host3_id=$resolved
    fi
    if [ -n "$host1_id" ] && [ -n "$host2_id" ] && [ -n "$host3_id" ]; then
      return 0
    fi

    if [ "$(date +%s)" -ge "$deadline" ]; then
      for entry in \
        "nico-local-host-1:$HOST1_SERIAL:$host1_id" \
        "nico-local-host-2:$HOST2_SERIAL:$host2_id" \
        "nico-local-host-3:$HOST3_SERIAL:$host3_id"; do
        IFS=: read -r name serial machine_id <<EOF
$entry
EOF
        [ -n "$machine_id" ] && continue
        echo "could not resolve discovered Expected Machine $name with serial $serial within ${WAIT_SECONDS}s" >&2
        report_expected_host_match "$serial"
      done
      return 1
    fi
    if [ "$announced" = false ]; then
      echo "waiting for all three NICo Expected Machines to bind to discovered hosts" >&2
      announced=true
    fi
    sleep 5
  done
}

wait_for_expected_hosts

host1=$(rest GET "/machine/$host1_id?includeMetadata=true")
host2=$(rest GET "/machine/$host2_id?includeMetadata=true")
host3=$(rest GET "/machine/$host3_id?includeMetadata=true")
site_id=$(printf '%s\n' "$host1" | jq -er '.siteId')

for host in "$host2" "$host3"; do
  host_site_id=$(printf '%s\n' "$host" | jq -er '.siteId')
  [ "$host_site_id" = "$site_id" ] || {
    echo "the three nico-local hosts do not belong to the same NICo site" >&2
    exit 1
  }
done

# Reuse the Site fabric block created by NICo bootstrap, or create it when the
# script targets a control plane without that bootstrap data. Allocate one
# bounded tenant subnet from the provider block. The Allocation is also the
# Tenant/Site association required by VPC creation.
ip_blocks=$(rest GET "/ipblock?siteId=$site_id&includeUsageStats=true&pageSize=100")
site_ip_block=$(printf '%s\n' "$ip_blocks" |
  jq -ec \
    --arg name "$SITE_IP_BLOCK_NAME" \
    --arg prefix "$SITE_IP_PREFIX" \
    --argjson length "$SITE_IP_PREFIX_LENGTH" \
    '[.[] |
      select(.tenantId == null) |
      select(.name == $name or (.prefix == $prefix and .prefixLength == $length))] |
     if length == 1 then .[0] else empty end' || true)
if [ -n "$site_ip_block" ]; then
  site_ip_block_id=$(printf '%s\n' "$site_ip_block" | jq -er '.id')
  site_ip_block_prefix=$(printf '%s\n' "$site_ip_block" | jq -er '.prefix')
  site_ip_block_length=$(printf '%s\n' "$site_ip_block" | jq -er '.prefixLength')
  [ "$site_ip_block_prefix" = "$SITE_IP_PREFIX" ] &&
    [ "$site_ip_block_length" = "$SITE_IP_PREFIX_LENGTH" ] || {
      echo "existing Site IP block $SITE_IP_BLOCK_NAME does not match $SITE_IP_PREFIX/$SITE_IP_PREFIX_LENGTH" >&2
      exit 1
    }
  echo "using existing Site IP block $SITE_IP_PREFIX/$SITE_IP_PREFIX_LENGTH ($site_ip_block_id)"
else
  payload=$(jq -nc \
    --arg name "$SITE_IP_BLOCK_NAME" \
    --arg site "$site_id" \
    --arg prefix "$SITE_IP_PREFIX" \
    --argjson length "$SITE_IP_PREFIX_LENGTH" \
    '{
      name: $name,
      description: "Provider block for the vmctl NICo host-link network",
      siteId: $site,
      routingType: "DatacenterOnly",
      prefix: $prefix,
      prefixLength: $length,
      protocolVersion: "IPv4"
    }')
  site_ip_block=$(rest POST /ipblock "$payload")
  site_ip_block_id=$(printf '%s\n' "$site_ip_block" | jq -er '.id')
  echo "created Site IP block $SITE_IP_PREFIX/$SITE_IP_PREFIX_LENGTH ($site_ip_block_id)"
fi

allocations=$(rest GET "/allocation?siteId=$site_id&tenantId=$tenant_id&resourceType=IPBlock&pageSize=100")
allocation=$(printf '%s\n' "$allocations" |
  jq -ec \
    --arg name "$ALLOCATION_NAME" \
    --arg block "$site_ip_block_id" \
    '[.[] |
      select(.name == $name or
        (.allocationConstraints | any(
          .resourceType == "IPBlock" and .resourceTypeId == $block)))] |
     if length == 1 then .[0] else empty end' || true)
if [ -n "$allocation" ]; then
  allocation_id=$(printf '%s\n' "$allocation" | jq -er '.id')
  allocation_block=$(printf '%s\n' "$allocation" |
    jq -er '.allocationConstraints[0].resourceTypeId')
  allocation_length=$(printf '%s\n' "$allocation" |
    jq -er '.allocationConstraints[0].constraintValue')
  [ "$allocation_block" = "$site_ip_block_id" ] &&
    [ "$allocation_length" = "$PREFIX_LENGTH" ] || {
      echo "existing network Allocation $ALLOCATION_NAME does not match the Site IP block" >&2
      exit 1
    }
  echo "using existing network Allocation $ALLOCATION_NAME ($allocation_id)"
else
  payload=$(jq -nc \
    --arg name "$ALLOCATION_NAME" \
    --arg tenant "$tenant_id" \
    --arg site "$site_id" \
    --arg block "$site_ip_block_id" \
    --argjson length "$PREFIX_LENGTH" \
    '{
      name: $name,
      description: "Tenant network allocation for the vmctl NICo lab",
      tenantId: $tenant,
      siteId: $site,
      allocationConstraints: [{
        resourceType: "IPBlock",
        resourceTypeId: $block,
        constraintType: "OnDemand",
        constraintValue: $length
      }]
    }')
  allocation=$(rest POST /allocation "$payload")
  allocation_id=$(printf '%s\n' "$allocation" | jq -er '.id')
  echo "created network Allocation $ALLOCATION_NAME ($allocation_id)"
fi

ip_block_id=$(printf '%s\n' "$allocation" |
  jq -er '.allocationConstraints[0].derivedResourceId')
ip_block=$(rest GET "/ipblock/$ip_block_id")
printf '%s\n' "$ip_block" |
  jq -e \
    --arg tenant "$tenant_id" \
    --arg prefix "$TENANT_IP_PREFIX" \
    --argjson length "$PREFIX_LENGTH" \
    '.tenantId == $tenant and .status == "Ready" and
     .prefix == $prefix and .prefixLength == $length' >/dev/null || {
  echo "the derived tenant IP block is not Ready at $TENANT_IP_PREFIX/$PREFIX_LENGTH" >&2
  exit 1
}

vpcs=$(rest GET "/vpc?siteId=$site_id&pageSize=100")
vpc=$(printf '%s\n' "$vpcs" |
  jq -ec --arg name "$VPC_NAME" \
    '[.[] | select(.name == $name)] | if length == 1 then .[0] else empty end' || true)
if [ -n "$vpc" ]; then
  vpc_id=$(printf '%s\n' "$vpc" | jq -er '.id')
  vpc_type=$(printf '%s\n' "$vpc" | jq -r '.networkVirtualizationType // empty')
  [ "$vpc_type" = FNN ] || {
    echo "existing VPC $VPC_NAME uses $vpc_type, expected FNN" >&2
    exit 1
  }
  echo "using existing VPC $VPC_NAME ($vpc_id)"
else
  payload=$(jq -nc \
    --arg name "$VPC_NAME" \
    --arg site "$site_id" \
    '{
      name: $name,
      description: "Two-host isolated VPC for the vmctl NICo lab",
      siteId: $site,
      networkVirtualizationType: "FNN",
      routingProfile: "internal"
    }')
  vpc=$(rest POST /vpc "$payload")
  vpc_id=$(printf '%s\n' "$vpc" | jq -er '.id')
  echo "created VPC $VPC_NAME ($vpc_id)"
fi
wait_for_status vpc "$vpc_id" "VPC $VPC_NAME"

prefixes=$(rest GET "/vpc-prefix?vpcId=$vpc_id&pageSize=100")
prefix=$(printf '%s\n' "$prefixes" |
  jq -ec --arg name "$PREFIX_NAME" \
    '[.[] | select(.name == $name)] | if length == 1 then .[0] else empty end' || true)
if [ -n "$prefix" ]; then
  prefix_id=$(printf '%s\n' "$prefix" | jq -er '.id')
  prefix_block=$(printf '%s\n' "$prefix" | jq -r '.ipBlockId // empty')
  prefix_length=$(printf '%s\n' "$prefix" | jq -r '.prefixLength // empty')
  [ "$prefix_block" = "$ip_block_id" ] || {
    echo "existing VPC prefix $PREFIX_NAME uses IP block $prefix_block, expected $ip_block_id" >&2
    exit 1
  }
  [ "$prefix_length" = "$PREFIX_LENGTH" ] || {
    echo "existing VPC prefix $PREFIX_NAME is /$prefix_length, expected /$PREFIX_LENGTH" >&2
    exit 1
  }
  echo "using existing VPC prefix $PREFIX_NAME ($prefix_id)"
else
  payload=$(jq -nc \
    --arg name "$PREFIX_NAME" \
    --arg vpc "$vpc_id" \
    --arg block "$ip_block_id" \
    --argjson length "$PREFIX_LENGTH" \
    '{name: $name, vpcId: $vpc, ipBlockId: $block, prefixLength: $length}')
  prefix=$(rest POST /vpc-prefix "$payload")
  prefix_id=$(printf '%s\n' "$prefix" | jq -er '.id')
  echo "created VPC prefix $PREFIX_NAME ($prefix_id)"
fi
wait_for_status vpc-prefix "$prefix_id" "VPC prefix $PREFIX_NAME"

instances_for_machine() {
  machine_id=$1
  rest GET "/instance?machineId=$machine_id&pageSize=100"
}

wait_for_no_instance() {
  machine_id=$1
  machine_name=$2
  deadline=$(( $(date +%s) + WAIT_SECONDS ))
  while :; do
    current=$(instances_for_machine "$machine_id")
    machine=$(rest GET "/machine/$machine_id")
    if printf '%s\n' "$current" | jq -e 'length == 0' >/dev/null &&
      printf '%s\n' "$machine" | jq -e '.instanceId == null' >/dev/null; then
      return 0
    fi
    [ "$(date +%s)" -lt "$deadline" ] || {
      echo "$machine_name still has an instance after ${WAIT_SECONDS}s" >&2
      return 1
    }
    sleep 5
  done
}

release_current_instance() {
  machine_id=$1
  machine_name=$2
  keep_target=${3:-false}
  current=$(instances_for_machine "$machine_id")
  count=$(printf '%s\n' "$current" | jq -r 'length')
  [ "$count" -le 1 ] || {
    echo "$machine_name unexpectedly has $count instances" >&2
    exit 1
  }
  if [ "$count" -eq 0 ]; then
    machine=$(rest GET "/machine/$machine_id")
    dangling_instance=$(printf '%s\n' "$machine" | jq -r '.instanceId // empty')
    [ -z "$dangling_instance" ] || {
      echo "$machine_name is allocated to instance $dangling_instance outside the current tenant" >&2
      exit 1
    }
    echo "$machine_name is already unallocated"
    return 0
  fi

  instance_id=$(printf '%s\n' "$current" | jq -er '.[0].id')
  current_vpc=$(printf '%s\n' "$current" | jq -r '.[0].vpcId // empty')
  current_prefix=$(printf '%s\n' "$current" |
    jq -r '.[0].interfaces[0].vpcPrefixId // empty')
  if [ "$keep_target" = true ] &&
    [ "$current_vpc" = "$vpc_id" ] &&
    [ "$current_prefix" = "$prefix_id" ]; then
    echo "$machine_name already has the desired allocation"
    return 0
  fi

  rest DELETE "/instance/$instance_id" '{}' >/dev/null
  echo "released $machine_name instance $instance_id"
  wait_for_no_instance "$machine_id" "$machine_name"
}

allocate_host() {
  number=$1
  machine_id=$2
  machine_name="nico-local-host-$number"
  current=$(instances_for_machine "$machine_id")
  if printf '%s\n' "$current" |
    jq -e --arg vpc "$vpc_id" --arg prefix "$prefix_id" \
      'length == 1 and .[0].vpcId == $vpc and .[0].interfaces[0].vpcPrefixId == $prefix' \
      >/dev/null; then
    return 0
  fi
  printf '%s\n' "$current" | jq -e 'length == 0' >/dev/null || {
    echo "$machine_name is not free for allocation" >&2
    exit 1
  }

  payload=$(jq -nc \
    --arg name "nico-local-instance-$number" \
    --arg tenant "$tenant_id" \
    --arg machine "$machine_id" \
    --arg vpc "$vpc_id" \
    --arg prefix "$prefix_id" \
    '{
      name: $name,
      description: "vmctl NICo local VPC connectivity instance",
      tenantId: $tenant,
      machineId: $machine,
      vpcId: $vpc,
      ipxeScript: "#!ipxe\nexit",
      phoneHomeEnabled: false,
      interfaces: [{vpcPrefixId: $prefix, isPhysical: true}],
      allowUnhealthyMachine: true
    }')
  instance=$(rest POST /instance "$payload")
  instance_id=$(printf '%s\n' "$instance" | jq -er '.id')
  echo "allocated $machine_name as instance $instance_id"
}

# Remove host 3 first so no convergence window can place all three hosts on the
# target VNI. Existing host 1/2 allocations are kept only when both the VPC and
# explicit VPC prefix already match.
release_current_instance "$host3_id" nico-local-host-3
release_current_instance "$host1_id" nico-local-host-1 true
release_current_instance "$host2_id" nico-local-host-2 true
allocate_host 1 "$host1_id"
allocate_host 2 "$host2_id"

host3_instances=$(instances_for_machine "$host3_id")
host3_machine=$(rest GET "/machine/$host3_id")
printf '%s\n' "$host3_instances" | jq -e 'length == 0' >/dev/null &&
  printf '%s\n' "$host3_machine" | jq -e '.instanceId == null' >/dev/null || {
    echo "nico-local-host-3 unexpectedly has an instance" >&2
    exit 1
  }

if [ "$REBOOT_HOSTS" = true ]; then
  for number in 1 2; do
    "$VM_BIN" stop "nico-local-host-$number" >/dev/null
  done
  for number in 1 2; do
    "$VM_BIN" start "nico-local-host-$number" >/dev/null
  done
  echo "power-cycled hosts 1 and 2 for NICo reboot acknowledgement"
fi

echo "NICo VPC configured: hosts 1 and 2 use $PREFIX_NAME; host 3 is unallocated"
