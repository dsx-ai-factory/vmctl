// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package hardwarestate

import (
	"crypto/sha256"
	"fmt"
)

// SFLinkIdentity survives CNI renames/moves and NVUE description changes.
// ifalias cannot be used: ifupdown2 clears it on apply. Alternative names are
// separate kernel identity, bounded to 72 bytes regardless of inventory key.
func SFLinkIdentity(key string) string {
	return fmt.Sprintf("nico-sf-%x", sha256.Sum256([]byte(key)))
}
