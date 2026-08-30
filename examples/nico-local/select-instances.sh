#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

nico_local_select_instances() {
  requested_numbers=${NICO_LOCAL_DPU_NUMBERS:-1}
  selected_numbers=
  selected_count=0

  for number in $requested_numbers; do
    case "$number" in
      1|2|3) ;;
      *)
        echo "NICO_LOCAL_DPU_NUMBERS accepts only space-separated DPU numbers 1, 2, and 3" >&2
        return 2
        ;;
    esac
    case " $selected_numbers " in
      *" $number "*)
        echo "NICO_LOCAL_DPU_NUMBERS must not contain duplicate DPU number $number" >&2
        return 2
        ;;
    esac
    selected_numbers="${selected_numbers:+$selected_numbers }$number"
    selected_count=$((selected_count + 1))
  done

  [ "$selected_count" -gt 0 ] || {
    echo "NICO_LOCAL_DPU_NUMBERS must select at least one DPU number" >&2
    return 2
  }

  NICO_LOCAL_DPU_NUMBERS=$selected_numbers
  NICO_LOCAL_DPU_COUNT=$selected_count
  NICO_LOCAL_FIRST_DPU_NUMBER=${selected_numbers%% *}
}
