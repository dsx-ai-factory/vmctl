#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu

kubectl=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
ss_command=${VM_NICO_SS_COMMAND:-ss}
incomplete=0

# Read-only, bounded probes. Select explicit fields rather than dumping Service
# annotations, pod environments or Secrets into the build/first-boot log.
capture() {
  label=$1
  shift
  printf '\nNICo network snapshot: %s\n' "$label"
  if timeout 20s "$@"; then
    return 0
  else
    result=$?
    printf 'warning: could not collect %s (exit %s); continuing snapshot\n' "$label" "$result" >&2
    incomplete=1
  fi
}

capture 'all Service allocations (including health-check ports)' \
  "$kubectl" --request-timeout=10s get services --all-namespaces -o \
  'custom-columns=NAMESPACE:.metadata.namespace,NAME:.metadata.name,TYPE:.spec.type,CLUSTER_IP:.spec.clusterIP,LB_IPS:.status.loadBalancer.ingress[*].ip,PORTS:.spec.ports[*].port,PROTOCOLS:.spec.ports[*].protocol,TARGET_PORTS:.spec.ports[*].targetPort,NODEPORTS:.spec.ports[*].nodePort,HEALTHCHECK_NODEPORT:.spec.healthCheckNodePort,ALLOCATE_LB_NODEPORTS:.spec.allocateLoadBalancerNodePorts,TRAFFIC_POLICY:.spec.externalTrafficPolicy,OWNER_KINDS:.metadata.ownerReferences[*].kind,OWNERS:.metadata.ownerReferences[*].name'
capture 'pod addresses and declared host ports' \
  "$kubectl" --request-timeout=10s get pods --all-namespaces -o \
  'custom-columns=NAMESPACE:.metadata.namespace,NAME:.metadata.name,NODE:.spec.nodeName,HOST_IP:.status.hostIP,POD_IP:.status.podIP,HOST_NETWORK:.spec.hostNetwork,HOSTPORTS:.spec.containers[*].ports[*].hostPort,INIT_HOSTPORTS:.spec.initContainers[*].ports[*].hostPort,PHASE:.status.phase'
capture 'node capacity, allocatable resources and scheduling constraints' \
  "$kubectl" --request-timeout=10s get nodes -o \
  'custom-columns=NAME:.metadata.name,CAPACITY_CPU:.status.capacity.cpu,CAPACITY_MEMORY:.status.capacity.memory,ALLOCATABLE_CPU:.status.allocatable.cpu,ALLOCATABLE_MEMORY:.status.allocatable.memory,ALLOCATABLE_PODS:.status.allocatable.pods,UNSCHEDULABLE:.spec.unschedulable,TAINT_KEYS:.spec.taints[*].key,TAINT_EFFECTS:.spec.taints[*].effect,CONDITIONS:.status.conditions[*].type,CONDITION_STATUSES:.status.conditions[*].status'
capture 'pod scheduling conditions and resource requests' \
  "$kubectl" --request-timeout=10s get pods --all-namespaces -o \
  'custom-columns=NAMESPACE:.metadata.namespace,NAME:.metadata.name,NODE:.spec.nodeName,PHASE:.status.phase,SCHEDULED:.status.conditions[?(@.type=="PodScheduled")].status,REASON:.status.conditions[?(@.type=="PodScheduled")].reason,MESSAGE:.status.conditions[?(@.type=="PodScheduled")].message,CPU_REQUESTS:.spec.containers[*].resources.requests.cpu,MEMORY_REQUESTS:.spec.containers[*].resources.requests.memory,INIT_CPU_REQUESTS:.spec.initContainers[*].resources.requests.cpu,INIT_MEMORY_REQUESTS:.spec.initContainers[*].resources.requests.memory,OVERHEAD_CPU:.spec.overhead.cpu,OVERHEAD_MEMORY:.spec.overhead.memory'
capture 'Kubernetes warning events' \
  "$kubectl" --request-timeout=10s get events --all-namespaces \
  --field-selector type=Warning --sort-by=.metadata.creationTimestamp -o \
  'custom-columns=NAMESPACE:.metadata.namespace,KIND:.involvedObject.kind,OBJECT:.involvedObject.name,REASON:.reason,MESSAGE:.message,COUNT:.count,FIRST_SEEN:.firstTimestamp,LAST_SEEN:.lastTimestamp'
capture 'guest host-network TCP listeners and UDP sockets' \
  "$ss_command" -H -l -n -t -u -p
exit "$incomplete"
