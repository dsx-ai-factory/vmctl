#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT

set -euo pipefail

readonly REPOSITORY_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
readonly COPYRIGHT='SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.'
readonly LICENSE_ID='SPDX-License-Identifier: MIT'

line() {
  sed -n "${2}{p;q;}" "$1"
}

report_missing() {
  printf 'Missing or misplaced MIT header: %s\n' \
    "$1" >&2
}

check_hash_header() {
  local file=$1 offset=0
  if [[ "$(line "$file" 1)" == '#!'* ]] \
      || [[ "$(line "$file" 1)" == '# syntax='* ]]; then
    offset=1
  fi
  [[ "$(line "$file" $((offset + 1)))" == "# $COPYRIGHT" ]] \
    && [[ "$(line "$file" $((offset + 2)))" == "# $LICENSE_ID" ]]
}

check_slash_header() {
  local file=$1
  [[ "$(line "$file" 1)" == "// $COPYRIGHT" ]] \
    && [[ "$(line "$file" 2)" == "// $LICENSE_ID" ]]
}

check_frr_header() {
  local file=$1
  # FRR's native configuration uses exclamation-mark comments.
  check_hash_header "$file" || {
    [[ "$(line "$file" 1)" == "! $COPYRIGHT" ]] \
      && [[ "$(line "$file" 2)" == "! $LICENSE_ID" ]]
  }
}

check_sidecar_header() {
  local file=$1
  [[ "$(line "$file" 1)" == "$COPYRIGHT" ]] \
    && [[ "$(line "$file" 2)" == "$LICENSE_ID" ]]
}

check_markdown_header() {
  local file=$1
  [[ "$(line "$file" 1)" == '<!--' ]] \
    && [[ "$(line "$file" 2)" == "$COPYRIGHT" ]] \
    && [[ "$(line "$file" 3)" == "$LICENSE_ID" ]] \
    && [[ "$(line "$file" 4)" == '-->' ]]
}

check_skill_header() {
  local file=$1
  [[ "$(line "$file" 1)" == '---' ]] \
    && [[ "$(line "$file" 2)" == "# $COPYRIGHT" ]] \
    && [[ "$(line "$file" 3)" == "# $LICENSE_ID" ]]
}

check_sql_header() {
  local file=$1
  [[ "$(line "$file" 1)" == "-- $COPYRIGHT" ]] \
    && [[ "$(line "$file" 2)" == "-- $LICENSE_ID" ]]
}

# C and XML permit SPDX tags inside block comments. Normalize only the
# opening header so tags in sample code or fixture payloads do not count.
check_comment_header() {
  local header
  header=$(sed -nE '1,12 {
    s/^[[:space:]]*(\/\*|\*|\/\/|<!--)[[:space:]]*//
    s/[[:space:]]*(\*\/|-->)[[:space:]]*$//
    s/\&amp;/\&/g
    p
  }' "$1")
  grep -Fxq "$COPYRIGHT" <<<"$header" \
    && [[ "$(grep -F 'SPDX-License-Identifier:' <<<"$header")" == "$LICENSE_ID" ]]
}

check_tla_header() {
  local file=$1 offset=0
  if [[ "$file" == *.tla ]]; then
    offset=1
  fi
  [[ "$(line "$file" $((offset + 1)))" == "\* $COPYRIGHT" ]] \
    && [[ "$(line "$file" $((offset + 2)))" == "\* $LICENSE_ID" ]]
}

source_files() {
  if [[ -e "$REPOSITORY_DIR/.git" ]]; then
    git -C "$REPOSITORY_DIR" ls-files --cached -z
  else
    # Source archives have no Git index. Check every file they contain.
    (cd "$REPOSITORY_DIR" && find . \( -type f -o -type l \) -printf '%P\0')
  fi
}

check_optional_header() {
  local declaration
  declaration=$(LC_ALL=C head -c 4096 -- "$1" | sed -nE '1,12 {
    s/^.*SPDX-License-Identifier:[[:space:]]*//
    t license
    b
    :license
    s/[[:space:]]*(\*\/|-->)[[:space:]]*$//
    s/[[:space:]]*$//
    p
  }') || return 1
  [[ -z "$declaration" || "$declaration" == MIT ]]
}

check_file() {
  local relative=$1 file=$REPOSITORY_DIR/$1 sidecar=$1.license
  case "$relative" in
    LICENSE)
      [[ -f "$file" && ! -L "$file" ]] \
        && [[ "$(line "$file" 1)" == "${COPYRIGHT#SPDX-FileCopyrightText: }" ]] \
        && grep -Fxq 'Permission is hereby granted, free of charge, to any person obtaining a' "$file"
      return
      ;;
    *.license)
      [[ -f "$file" && ! -L "$file" ]] && check_sidecar_header "$file"
      return
      ;;
  esac

  if [[ -n "${tracked[$sidecar]+present}" ]]; then
    # The sidecar is checked as its own file. A contradictory declaration
    # in a text file's header cannot be overridden by an adjacent sidecar.
    if [[ ! -L "$file" && -f "$file" ]]; then
      check_optional_header "$file" || return 1
    fi
    [[ -f "$file" || -L "$file" ]]
    return
  fi

  [[ -f "$file" && ! -L "$file" ]] || return 1
  case "$relative" in
    # Images, dependency metadata, and the contribution notice do not
    # require source headers. Check any SPDX declaration they carry.
    CONTRIBUTING.md|*.png|go.mod|*/go.mod|go.sum|*/go.sum|docs/uv.lock)
      check_optional_header "$file"
      ;;
    # Test inputs consumed as data or used as presence markers.
    internal/installermedia/testdata/installer.efi.hex|internal/projectconfig/testdata/default-registry/.vm.cfg|\
    integration/tests/*/l1-topology|library/bmc/tests/*/requires-power-daemon)
      check_optional_header "$file"
      ;;
    */frr.conf) check_frr_header "$file" ;;
    *.go|*.rs) check_slash_header "$file" ;;
    *.c|*.h|*.inc|*.css|*.svg) check_comment_header "$file" ;;
    */SKILL.md) check_skill_header "$file" ;;
    *.md|*.html) check_markdown_header "$file" ;;
    *.sql) check_sql_header "$file" ;;
    *.tla|spec/lifecycle/*.cfg) check_tla_header "$file" ;;
    *) check_hash_header "$file" ;;
  esac
}

inventory=$(mktemp)
trap 'rm -f -- "$inventory"' EXIT
source_files > "$inventory"
declare -A tracked=()
while IFS= read -r -d '' relative; do
  tracked["$relative"]=1
done < "$inventory"

status=0
while IFS= read -r -d '' relative; do
  if ! check_file "$relative"; then
    report_missing "$relative"
    status=1
  fi
done < "$inventory"

if [[ "$status" != 0 ]]; then
  exit "$status"
fi
printf 'MIT license headers are complete.\n'
