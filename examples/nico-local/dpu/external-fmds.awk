# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
$1 == "carbide_dpu_agent_fmds_external_connected" {
  samples++
  if ($2 == "1") connected++
}
END { exit !(samples == 1 && connected == 1) }
