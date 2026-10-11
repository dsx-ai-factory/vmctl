#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
interface=$(ip -j address | python3 -c 'import json,sys; print(next(i["ifname"] for i in json.load(sys.stdin) if any(a.get("local")=="192.168.50.250" for a in i["addr_info"])))')
cat >/etc/dpf-dhcp.conf <<CONF
port=0
interface=$interface
bind-interfaces
except-interface=lo
dhcp-range=192.168.50.100,192.168.50.140,255.255.255.0,12h
dhcp-option=3,192.168.50.250
dhcp-option=6,1.1.1.1
dhcp-host=02:00:00:01:00:03,192.168.50.21
dhcp-host=02:00:00:02:00:03,192.168.50.22
dhcp-host=02:00:00:01:00:01,192.168.50.41
dhcp-host=02:00:00:02:00:01,192.168.50.42
dhcp-host=02:00:00:01:00:04,192.168.50.51
dhcp-host=02:00:00:02:00:04,192.168.50.52
CONF
dnsmasq --test --conf-file=/etc/dpf-dhcp.conf
cat >/etc/systemd/system/dpf-dhcp.service <<'UNIT'
[Unit]
Description=DHCP for DPF lab BMCs and DPUs
After=network-online.target
Wants=network-online.target
[Service]
ExecStart=/usr/sbin/dnsmasq --keep-in-foreground --conf-file=/etc/dpf-dhcp.conf
Restart=on-failure
[Install]
WantedBy=multi-user.target
UNIT
cat >/usr/local/sbin/dpf-route <<'ROUTE'
#!/usr/bin/env bash
set -euo pipefail
sysctl -w net.ipv4.ip_forward=1
uplink=$(ip -4 route show default | awk 'NR==1 {print $5}')
[[ -n $uplink ]]
if ! iptables -t nat -C POSTROUTING -s 192.168.50.0/24 -o "$uplink" -j MASQUERADE 2>/dev/null; then
  iptables -t nat -A POSTROUTING -s 192.168.50.0/24 -o "$uplink" -j MASQUERADE
fi
ROUTE
chmod 755 /usr/local/sbin/dpf-route
cat >/etc/systemd/system/dpf-route.service <<'UNIT'
[Unit]
Description=DPF lab admin network egress
After=network-online.target
Wants=network-online.target
[Service]
Type=oneshot
ExecStart=/usr/local/sbin/dpf-route
RemainAfterExit=yes
[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable --now dpf-dhcp.service dpf-route.service
