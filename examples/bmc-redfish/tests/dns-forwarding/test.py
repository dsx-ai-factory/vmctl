#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Keep gateway DNS forwarding coupled to the resolver learned by DHCP."""

from pathlib import Path
import re
import unittest


class DNSForwardingTest(unittest.TestCase):
    def test_forwarding_uses_upstream_resolvers_instead_of_a_fixed_address(self):
        example = Path(__file__).resolve().parents[2]
        recipe = (example / "nat-gateway/Image.pkr.hcl").read_text()
        match = re.search(r"<<-DNSMASQ\n(.*?)\n\s*DNSMASQ", recipe, re.S)
        self.assertIsNotNone(match, "gateway dnsmasq configuration is missing")
        options = [line.strip() for line in match.group(1).splitlines()]
        self.assertIn("resolv-file=/run/systemd/resolve/resolv.conf", options)
        self.assertNotIn("no-resolv", options)
        self.assertFalse(any(option.startswith("server=") for option in options))


if __name__ == "__main__":
    unittest.main()
