<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Security policy

## Supported versions

Before the first public release, security fixes land on `main`. After 1.0, the
latest 1.x release receives security fixes. Older minors may require upgrading
to the latest 1.x release; support for a superseded line is announced in its
release notes rather than implied indefinitely.

## Reporting a vulnerability

Do not open a public issue for a suspected vulnerability. Use **Report a
vulnerability** on this repository's Security page to create a private GitHub
security advisory. If that control is unavailable, open a public issue that
contains no vulnerability details and asks the maintainer to enable a private
reporting channel.

Include the affected version and revision from `vm version --format json`, host
distribution and architecture, impact, prerequisites, and the smallest safe
reproduction. Do not attach registry credentials, SSH private keys, VM disks,
state databases, or other sensitive data unless the maintainer explicitly
requests a protected transfer.

The maintainer will coordinate validation, remediation, release notes, and
disclosure through the private advisory. Public timelines depend on severity,
reproducibility, and the availability of a safe fix; this policy does not
promise a fixed response or remediation deadline.
