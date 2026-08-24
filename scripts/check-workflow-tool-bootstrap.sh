#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

script_directory="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
readonly script_directory
repository_directory="$(cd "${script_directory}/.." && pwd)"
readonly repository_directory
workflow_directory="${1:-${repository_directory}/.github/workflows}"
readonly workflow_directory
workflow_count=0

if [[ ! -d "$workflow_directory" ]]; then
    echo "Workflow directory does not exist: $workflow_directory" >&2
    exit 1
fi

for workflow in "$workflow_directory"/*.yml "$workflow_directory"/*.yaml; do
    [[ -e "$workflow" ]] || continue
    ((workflow_count += 1))

    awk -v workflow="$workflow" '
        $0 == "jobs:" {
            in_jobs = 1
            next
        }
        !in_jobs {
            next
        }
        /^  [[:alnum:]_-]+:$/ {
            installed = 0
            next
        }
        /^[[:space:]]+run:[[:space:]]+\.\/install_just\.sh[[:space:]]*$/ {
            installed = 1
            next
        }
        /^[[:space:]]+run:[[:space:]]+just([[:space:]]|$)/ ||
        /^[[:space:]]+just([[:space:]]|$)/ ||
        /command -v just/ {
            if (!installed) {
                printf "%s:%d: install just before using it\n", workflow, NR > "/dev/stderr"
                failed = 1
            }
        }
        END {
            exit failed
        }
    ' "$workflow"
done

if [[ "$workflow_count" -eq 0 ]]; then
    echo "Workflow directory does not contain YAML files: $workflow_directory" >&2
    exit 1
fi

echo "Workflow tool bootstraps are ordered correctly."
