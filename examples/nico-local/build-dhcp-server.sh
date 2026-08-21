#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
core_image=${NICO_LOCAL_CORE_IMAGE:-localhost:5000/nico/nvmetal-carbide:dns-bringup-local-20260818}
runtime_image=${NICO_LOCAL_RUNTIME_IMAGE:-localhost:5000/nico/nico-runtime-container:dns-bringup-local-20260818-amd64}
dhcp_image=${NICO_LOCAL_DHCP_SERVER_BUILD_IMAGE:-localhost:5000/nico/forge-dhcp-server:nico-local}

docker buildx build --platform linux/amd64 --push \
  --build-arg "NICO_RUNTIME_IMAGE=$runtime_image" \
  --build-arg "NICO_CORE_IMAGE=$core_image" \
  --build-arg NICO_GIT_REVISION=nico-local \
  --file "$example_dir/../nico-e2e/images/dhcp-server/Dockerfile" \
  --tag "$dhcp_image" "$example_dir/../nico-e2e"

printf '%s\n' "$dhcp_image"
