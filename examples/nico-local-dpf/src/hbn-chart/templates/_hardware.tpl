{{/* SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0 */}}
{{- define "hbn.hardwareMounts" -}}
- name: nico-hbn-ip
  mountPath: /usr/local/sbin/ip
  readOnly: true
- name: nico-platform-detect
  mountPath: /usr/bin/platform-detect
  readOnly: true
- name: nico-sf-inventory
  mountPath: /var/lib/nico-local/hardware
  readOnly: true
{{- end -}}

{{- define "hbn.nvueProbe" -}}
command: ["curl", "--fail", "--silent", "--show-error", "--max-time", "3", "--unix-socket", "/run/nvue/nvue.sock", "http://localhost/nvue_v1/system"]
{{- end -}}
