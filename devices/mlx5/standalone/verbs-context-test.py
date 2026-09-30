#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Use the installed libibverbs/libmlx5 ABI to check DOCA's DEVX prerequisite.

No kernel or userspace substitutes. Context open plus a firmware query is not
proof of full DOCA rule/offload support. Both native PFs must be bound to verbs.
"""
import ctypes as C
import os
import unittest

verbs = C.CDLL("libibverbs.so.1", use_errno=True)
mlx5 = C.CDLL("libmlx5.so.1", use_errno=True)
verbs.ibv_get_device_list.argtypes = [C.POINTER(C.c_int)]
verbs.ibv_get_device_list.restype = C.POINTER(C.c_void_p)
verbs.ibv_free_device_list.argtypes = [C.POINTER(C.c_void_p)]
verbs.ibv_free_device_list.restype = None
verbs.ibv_get_device_name.argtypes = [C.c_void_p]
verbs.ibv_get_device_name.restype = C.c_char_p
verbs.ibv_open_device.argtypes = [C.c_void_p]
verbs.ibv_open_device.restype = C.c_void_p
verbs.ibv_close_device.argtypes = [C.c_void_p]
verbs.ibv_close_device.restype = C.c_int
mlx5.mlx5dv_is_supported.argtypes = [C.c_void_p]
mlx5.mlx5dv_is_supported.restype = C.c_bool


class ContextAttr(C.Structure):
    # Public mlx5dv_context_attr; optional fd array absent when comp_mask=0.
    _fields_ = [("flags", C.c_uint32), ("comp_mask", C.c_uint64), ("fds", C.c_void_p)]


mlx5.mlx5dv_open_device.argtypes = [C.c_void_p, C.POINTER(ContextAttr)]
mlx5.mlx5dv_open_device.restype = C.c_void_p
mlx5.mlx5dv_devx_general_cmd.argtypes = [C.c_void_p, C.c_void_p, C.c_size_t, C.c_void_p, C.c_size_t]
mlx5.mlx5dv_devx_general_cmd.restype = C.c_int
mlx5.mlx5dv_devx_umem_reg.argtypes = [C.c_void_p, C.c_void_p, C.c_size_t, C.c_uint32]
mlx5.mlx5dv_devx_umem_reg.restype = C.c_void_p
mlx5.mlx5dv_devx_umem_dereg.argtypes = [C.c_void_p]
mlx5.mlx5dv_devx_umem_dereg.restype = C.c_int


class ContextTests(unittest.TestCase):
    def setUp(self):
        count = C.c_int()
        self.inventory = verbs.ibv_get_device_list(C.byref(count))
        self.assertTrue(self.inventory, os.strerror(C.get_errno()))
        self.addCleanup(verbs.ibv_free_device_list, self.inventory)
        self.devices = [self.inventory[i] for i in range(count.value)
                        if mlx5.mlx5dv_is_supported(self.inventory[i])]

    def test_00_inventory(self):
        self.assertGreaterEqual(len(self.devices), 2, "both native PFs need verbs registration")

    def test_01_basic_context(self):
        self.assertTrue(self.devices, "no mlx5 verbs device")
        for device in self.devices:
            with self.subTest(device=verbs.ibv_get_device_name(device).decode()):
                ctx = verbs.ibv_open_device(device)
                self.assertTrue(ctx, os.strerror(C.get_errno()))
                self.assertEqual(verbs.ibv_close_device(ctx), 0, os.strerror(C.get_errno()))

    def test_02_devx_context_and_query(self):
        self.assertTrue(self.devices, "no mlx5 verbs device")
        for device in self.devices:
            with self.subTest(device=verbs.ibv_get_device_name(device).decode()):
                ctx = mlx5.mlx5dv_open_device(device, C.byref(ContextAttr(flags=1)))
                self.assertTrue(ctx, "DEVX open: " + os.strerror(C.get_errno()))
                try:
                    request = (C.c_ubyte * 16)(1, 0, 0, 0, 0, 0, 0, 1)
                    response = (C.c_ubyte * 4112)()
                    error = mlx5.mlx5dv_devx_general_cmd(ctx, request, len(request), response, len(response))
                    self.assertEqual(error, 0, os.strerror(C.get_errno()))
                    self.assertEqual(response[0], 0, "QUERY_HCA_CAP firmware status")
                finally:
                    self.assertEqual(verbs.ibv_close_device(ctx), 0, os.strerror(C.get_errno()))

    def test_03_devx_user_memory(self):
        self.assertTrue(self.devices, "no mlx5 verbs device")
        for device in self.devices:
            with self.subTest(device=verbs.ibv_get_device_name(device).decode()):
                ctx = mlx5.mlx5dv_open_device(device, C.byref(ContextAttr(flags=1)))
                self.assertTrue(ctx, "DEVX open: " + os.strerror(C.get_errno()))
                try:
                    page_size = os.sysconf("SC_PAGE_SIZE")
                    backing = C.create_string_buffer(2 * page_size)
                    address = (C.addressof(backing) + page_size - 1) & ~(page_size - 1)
                    # IBV_ACCESS_LOCAL_WRITE: completion queues are device-written.
                    umem = mlx5.mlx5dv_devx_umem_reg(ctx, address, page_size, 1)
                    self.assertTrue(umem, "UMEM registration: " + os.strerror(C.get_errno()))
                    self.assertEqual(mlx5.mlx5dv_devx_umem_dereg(umem), 0,
                                     "UMEM deregistration: " + os.strerror(C.get_errno()))
                finally:
                    self.assertEqual(verbs.ibv_close_device(ctx), 0, os.strerror(C.get_errno()))


if __name__ == "__main__":
    unittest.main(verbosity=2)
