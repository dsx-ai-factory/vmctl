# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
/^ neighbor dpu[0-9]+b? interface peer-group DPUS$/ {next}
/^ address-family ipv4 unicast$/ && !inserted {
  inserted=1
  for (i=1; i<=count; i++) {
    print " neighbor dpu" i " interface peer-group DPUS"
    print " neighbor dpu" i "b interface peer-group DPUS"
  }
}
{print}
