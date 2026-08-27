# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# List every discoverable example test key.
[group("test")]
[working-directory: "."]
test-examples-list:
    @bash examples/run-test.sh --list

# Validate all example test definitions, or one named test, without running them.
[group("check")]
[working-directory: "."]
check-examples name="all":
    bash examples/run-test.sh --check "{{ name }}"

# Run all example tests, or one named test.
[group("test")]
[working-directory: "."]
test-examples name="all":
    bash examples/run-test.sh --test "{{ name }}"
