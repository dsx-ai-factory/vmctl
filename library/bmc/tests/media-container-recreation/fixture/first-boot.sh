#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

/usr/local/libexec/vm-library-authorize-key
systemctl start recreation-media-http.service
systemctl start vm-bmc-mock.service
