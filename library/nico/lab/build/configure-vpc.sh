#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

REST_API=${NICO_LOCAL_REST_API:-http://127.0.0.1:18388/v2/org/ncx/nico}
TOKEN_FILE=${NICO_REST_TOKEN_FILE:--}
TOKEN_COMMAND=${NICO_REST_TOKEN_COMMAND:-}
MACHINE_PREFIX=${NICO_LOCAL_MACHINE_PREFIX:-nico-local}
OPERATING_SYSTEM_NAME=${NICO_LOCAL_OPERATING_SYSTEM_NAME:-nico-local-ubuntu}
VPC_NAME=${NICO_LOCAL_VPC_NAME:-nico-local-two-hosts}
PREFIX_NAME=${NICO_LOCAL_VPC_PREFIX_NAME:-nico-local-host-network}
PREFIX_LENGTH=${NICO_LOCAL_VPC_PREFIX_LENGTH:-29}
SITE_IP_BLOCK_NAME=${NICO_LOCAL_SITE_IP_BLOCK_NAME:-nico-local-site-network}
SITE_IP_PREFIX=${NICO_LOCAL_SITE_IP_PREFIX:-10.123.0.0}
SITE_IP_PREFIX_LENGTH=${NICO_LOCAL_SITE_IP_PREFIX_LENGTH:-24}
TENANT_IP_PREFIX=${NICO_LOCAL_TENANT_IP_PREFIX:-10.123.0.0}
ALLOCATION_NAME=${NICO_LOCAL_ALLOCATION_NAME:-nico-local-network-allocation}
WAIT_SECONDS=${NICO_LOCAL_VPC_WAIT_SECONDS:-600}
VERIFY_UNALLOCATED_HOST=${NICO_LOCAL_VERIFY_UNALLOCATED_HOST:-true}

case "$VERIFY_UNALLOCATED_HOST" in
  true|false) ;;
  *) echo "NICO_LOCAL_VERIFY_UNALLOCATED_HOST must be true or false" >&2; exit 1 ;;
esac

HOST1_SERIAL=${NICO_LOCAL_HOST1_SERIAL:-020000010004}
HOST2_SERIAL=${NICO_LOCAL_HOST2_SERIAL:-020000020004}
HOST3_SERIAL=${NICO_LOCAL_HOST3_SERIAL:-020000030004}

for command in curl jq timeout; do
  command -v "$command" >/dev/null 2>&1 || {
    echo "$command is required" >&2
    exit 1
  }
done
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

# The caller can supply its token issuer without coupling this helper to an IdP.
refresh_allocation_token() {
  [ -n "$TOKEN_COMMAND" ] || return 0
  token=$(timeout --kill-after=1s 30s "$TOKEN_COMMAND") || {
    echo 'failed to obtain a fresh token after instance allocation' >&2
    return 1
  }
  [ -n "$token" ] || {
    echo 'token issuer returned an empty token after instance allocation' >&2
    return 1
  }
}

# Supply the bearer header through curl's standard-input config so the token
# never appears in process arguments. This helper uses only the published NICo
# REST API used by a lab owner.
rest() {
  method=$1
  path=$2
  payload=${3:-}
  # Retry only reads: curl retries transient HTTP responses and timeouts,
  # while authentication failures and mutations remain terminal.
  set -- --fail-with-body
  budget=30
  if [ "$method" = GET ]; then
    if [ -n "${REST_DEADLINE:-}" ]; then
      budget=$(( REST_DEADLINE - $(date +%s) ))
      [ "$budget" -gt 0 ] || budget=1
    fi
    set -- --fail --retry 1000 --retry-connrefused --retry-delay 1 --retry-max-time "$budget"
  fi
  if [ -n "$payload" ]; then
    if response=$(printf 'header = "Authorization: Bearer %s"\n' "$token" |
      timeout --kill-after=1s "${budget}s" curl "$@" --config - --silent --show-error --connect-timeout 5 --max-time 30 \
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
      timeout --kill-after=1s "${budget}s" curl "$@" --config - --silent --show-error --connect-timeout 5 --max-time 30 \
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
  REST_DEADLINE=$deadline
  while :; do
    object=$(rest GET "/$resource/$id")
    status=$(printf '%s\n' "$object" | jq -r '.status // empty')
    case "$status" in
      Ready)
        unset REST_DEADLINE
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

# DPU service readiness can precede Scout registration and REST inventory
# propagation. Refresh both inventories until this host has been discovered.
wait_for_expected_host() {
  expected_name=$1
  expected_serial=$2
  discovery_deadline=$(( $(date +%s) + WAIT_SECONDS ))
  REST_DEADLINE=$discovery_deadline
  while :; do
    expected_machines=$(rest GET '/expected-machine?pageSize=100') || return 1
    machines=$(rest GET '/machine?includeMetadata=true&pageSize=100') || return 1
    if discovered_id=$(machine_id_for_expected_host "$expected_name" "$expected_serial"); then
      printf '%s\n' "$discovered_id"
      unset REST_DEADLINE
      return 0
    fi
    if [ "$(date +%s)" -ge "$discovery_deadline" ]; then
      echo "could not resolve discovered Expected Machine $expected_name with serial $expected_serial within ${WAIT_SECONDS}s" >&2
      report_expected_host_match "$expected_serial"
      return 1
    fi
    echo "Waiting for Scout discovery of $expected_name" >&2
    sleep 5
  done
}

HOST1_NAME="$MACHINE_PREFIX-host-1"
HOST2_NAME="$MACHINE_PREFIX-host-2"
HOST3_NAME="$MACHINE_PREFIX-host-3"

host1_id=$(wait_for_expected_host "$HOST1_NAME" "$HOST1_SERIAL")
host2_id=$(wait_for_expected_host "$HOST2_NAME" "$HOST2_SERIAL")
if [ "$VERIFY_UNALLOCATED_HOST" = true ]; then
  host3_id=$(wait_for_expected_host "$HOST3_NAME" "$HOST3_SERIAL")
fi

host1=$(rest GET "/machine/$host1_id?includeMetadata=true")
host2=$(rest GET "/machine/$host2_id?includeMetadata=true")
host3=
if [ "$VERIFY_UNALLOCATED_HOST" = true ]; then
  host3=$(rest GET "/machine/$host3_id?includeMetadata=true")
fi
site_id=$(printf '%s\n' "$host1" | jq -er '.siteId')

for host in "$host2" "$host3"; do
  [ -n "$host" ] || continue
  host_site_id=$(printf '%s\n' "$host" | jq -er '.siteId')
  [ "$host_site_id" = "$site_id" ] || {
    echo "the selected $MACHINE_PREFIX hosts do not belong to the same NICo site" >&2
    exit 1
  }
done

# Reuse the Site fabric block created in the lab image, or create it when the
# script targets a control plane without that static data. Allocate one bounded
# tenant subnet from the provider block. The Allocation is also the
# Tenant/Site association required by VPC creation.
ip_blocks=$(rest GET "/ipblock?siteId=$site_id&includeUsageStats=true&pageSize=100")
site_ip_block=$(printf '%s\n' "$ip_blocks" |
  jq -c \
    --arg name "$SITE_IP_BLOCK_NAME" \
    --arg prefix "$SITE_IP_PREFIX" \
    --argjson length "$SITE_IP_PREFIX_LENGTH" \
    '[.[] |
      select(.tenantId == null) |
      select(.name == $name or (.prefix == $prefix and .prefixLength == $length))] |
     if length == 0 then empty elif length == 1 then .[0] else error("ambiguous matching resources") end')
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
  jq -c \
    --arg name "$ALLOCATION_NAME" \
    --arg block "$site_ip_block_id" \
    '[.[] |
      select(.name == $name or
        (.allocationConstraints | any(
          .resourceType == "IPBlock" and .resourceTypeId == $block)))] |
     if length == 0 then empty elif length == 1 then .[0] else error("ambiguous matching resources") end')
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
  jq -c --arg name "$VPC_NAME" \
    '[.[] | select(.name == $name)] | if length == 0 then empty elif length == 1 then .[0] else error("ambiguous matching resources") end')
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
  jq -c --arg name "$PREFIX_NAME" \
    '[.[] | select(.name == $name)] | if length == 0 then empty elif length == 1 then .[0] else error("ambiguous matching resources") end')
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

wait_for_allocatable_machine() {
  allocatable_id=$1
  allocatable_name=$2
  machine_deadline=$(( $(date +%s) + WAIT_SECONDS ))
  REST_DEADLINE=$machine_deadline
  while :; do
    machine=$(rest GET "/machine/$allocatable_id?includeMetadata=true")
    machine_status=$(printf '%s\n' "$machine" | jq -r '.status // "Unknown"')
    controller_state=$(printf '%s\n' "$machine" | jq -r '.metadata.lifecycleState.value // "unknown"')
    # Match NICo's existing allowUnhealthyMachine policy: health alerts may
    # mask a Ready controller, but cannot bypass host initialization.
    case "$machine_status:$controller_state" in
      Ready:*|*:Ready*) unset REST_DEADLINE; return 0 ;;
    esac
    case "$machine_status" in
      Initializing|Reset|Unknown) ;;
      *)
        echo "$allocatable_name cannot be allocated (status: $machine_status; controller state: $controller_state)" >&2
        return 1
        ;;
    esac
    if [ "$(date +%s)" -ge "$machine_deadline" ]; then
      echo "$allocatable_name did not become allocatable within ${WAIT_SECONDS}s (status: $machine_status; controller state: $controller_state)" >&2
      return 1
    fi
    echo "Waiting for $allocatable_name to become allocatable (status: $machine_status; controller state: $controller_state)" >&2
    sleep 5
  done
}

operating_systems=$(rest GET '/operating-system?pageSize=100')
operating_system=$(printf '%s\n' "$operating_systems" |
  jq -c --arg name "$OPERATING_SYSTEM_NAME" \
    '[.[] | select(.name == $name)] | if length == 0 then empty elif length == 1 then .[0] else error("ambiguous matching resources") end')
[ -n "$operating_system" ] || {
  echo "NICo operating system $OPERATING_SYSTEM_NAME does not exist" >&2
  exit 1
}
operating_system_id=$(printf '%s\n' "$operating_system" | jq -er '.id')
printf '%s\n' "$operating_system" |
  jq -e '.type == "Image" and .imageUrl != null and .imageSha != null' >/dev/null || {
  echo "NICo operating system $OPERATING_SYSTEM_NAME is not an image-based definition" >&2
  exit 1
}

allocate_host() {
  number=$1
  machine_id=$2
  machine_name="$MACHINE_PREFIX-host-$number"
  current=$(instances_for_machine "$machine_id")
  if printf '%s\n' "$current" |
    jq -e --arg vpc "$vpc_id" --arg prefix "$prefix_id" --arg os "$operating_system_id" \
      'length == 1 and .[0].vpcId == $vpc and
       .[0].operatingSystemId == $os and
       .[0].interfaces[0].vpcPrefixId == $prefix' \
      >/dev/null; then
    instance_id=$(printf '%s\n' "$current" | jq -er '.[0].id')
    refresh_allocation_token
    wait_for_status instance "$instance_id" "instance for $machine_name"
    echo "$machine_name already has the desired operating system and network"
    return 0
  fi
  printf '%s\n' "$current" | jq -e 'length == 0' >/dev/null || {
    echo "$machine_name is not free for allocation" >&2
    exit 1
  }
  wait_for_allocatable_machine "$machine_id" "$machine_name"

  payload=$(jq -nc \
    --arg name "$MACHINE_PREFIX-instance-$number" \
    --arg tenant "$tenant_id" \
    --arg machine "$machine_id" \
    --arg vpc "$vpc_id" \
    --arg prefix "$prefix_id" \
    --arg os "$operating_system_id" \
    '{
      name: $name,
      description: "vmctl NICo lab instance installed through the public API",
      tenantId: $tenant,
      machineId: $machine,
      vpcId: $vpc,
      operatingSystemId: $os,
      phoneHomeEnabled: true,
      interfaces: [{vpcPrefixId: $prefix, isPhysical: true}],
      allowUnhealthyMachine: true
    }')
  instance=$(rest POST /instance "$payload")
  instance_id=$(printf '%s\n' "$instance" | jq -er '.id')
  echo "allocated $machine_name as instance $instance_id"
  refresh_allocation_token
  wait_for_status instance "$instance_id" "instance for $machine_name"
}

# Initial provisioning is intentionally non-destructive. A host already used by
# a different Instance is reported for an owner to resolve; this example does
# not silently delete or replace tenant resources.
allocate_host 1 "$host1_id"
allocate_host 2 "$host2_id"

if [ "$VERIFY_UNALLOCATED_HOST" = true ]; then
  host3_instances=$(instances_for_machine "$host3_id")
  host3_machine=$(rest GET "/machine/$host3_id")
  printf '%s\n' "$host3_instances" | jq -e 'length == 0' >/dev/null &&
    printf '%s\n' "$host3_machine" | jq -e '.instanceId == null' >/dev/null || {
      echo "$HOST3_NAME unexpectedly has an instance" >&2
      exit 1
    }
  echo "NICo tenant configured: $HOST1_NAME and $HOST2_NAME use $PREFIX_NAME and $OPERATING_SYSTEM_NAME; $HOST3_NAME is unallocated"
else
  echo "NICo tenant configured: $HOST1_NAME and $HOST2_NAME use $PREFIX_NAME and $OPERATING_SYSTEM_NAME; third-host isolation was not checked"
fi
