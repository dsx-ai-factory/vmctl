#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
here=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=source.env
source "$here/source.env"
prefix=/usr/local
destdir=${DESTDIR:-}
while (($#)); do
  case "$1" in
    --prefix|--destdir)
      (($# >= 2)) || { echo "missing value for $1" >&2; exit 2; }
      if [[ $1 == --prefix ]]; then prefix=$2; else destdir=$2; fi
      shift 2 ;;
    *) echo "usage: $0 [--prefix /usr/local] [--destdir ROOT]" >&2; exit 2 ;;
  esac
done
[[ $(uname -s) == Linux ]] || { echo 'RShim daemon build requires Linux' >&2; exit 1; }
[[ $prefix == /* ]] || { echo '--prefix must be absolute' >&2; exit 2; }
[[ -z $destdir || $destdir == /* ]] || { echo '--destdir must be absolute' >&2; exit 2; }
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
archive=${RSHIM_SOURCE_ARCHIVE:-$work/source.tar.gz}
if [[ -z ${RSHIM_SOURCE_ARCHIVE:-} ]]; then
  curl --fail --location --retry 3 --connect-timeout 30 \
    "https://codeload.github.com/Mellanox/rshim-user-space/tar.gz/$RSHIM_REVISION" \
    -o "$archive"
fi
printf '%s  %s\n' "$RSHIM_SOURCE_SHA256" "$archive" | sha256sum --check --status
mkdir "$work/source"
tar -xzf "$archive" --strip-components=1 -C "$work/source"
cd "$work/source"
patch --batch --forward --fuzz=0 -p1 < "$here/rshim-vmctl-dma.patch"
cp "$here/src/rshim_dma.c" "$here/src/rshim_dma.h" \
   "$here/src/rshim_dma_vfio.c" "$here/src/rshim_dma_vfio.h" src/
bash bootstrap.sh
./configure --prefix="$prefix" --with-systemdsystemunitdir=no
make -j"${RSHIM_BUILD_JOBS:-2}"
# Only the daemon is replaced. The image owns bfb-install, services and config.
make -C src DESTDIR="$destdir" install
