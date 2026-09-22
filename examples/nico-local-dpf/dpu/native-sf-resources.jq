# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
(.items | length) == $count and all(.items[];
  ((.status.capacity["nvidia.com/bf_sf"] // "0" | tonumber) >= $configured) and
  .status.allocatable["nvidia.com/bf_sf"] == .status.capacity["nvidia.com/bf_sf"])
