// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package wireguard

import "time"

func timeFromUnix(seconds int64) time.Time { return time.Unix(seconds, 0).UTC() }
