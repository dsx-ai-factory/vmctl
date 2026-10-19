#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import errno,hashlib,ipaddress,json,os,pathlib,socket,subprocess,sys
number=int(sys.argv[1]);phase=sys.argv[2]
if number not in (1,2) or phase not in ('write','read'):raise SystemExit('Expected host number and write/read phase')
server='198.18.250.10';mount=pathlib.Path('/mnt/nico-netris-nfs-qualification')
routes=json.loads(subprocess.check_output(['ip','-j','route','get',server],text=True))
route=routes[0];source=route.get('prefsrc') or route.get('src')
if not source or ipaddress.ip_address(source) not in ipaddress.ip_network('10.123.0.0/29'):raise RuntimeError('NFS route does not use the allocated tenant subnet: '+str(route))
print('tenant route',json.dumps(route),flush=True)
with socket.create_connection((server,2049),timeout=10):pass
mount.mkdir(exist_ok=True)
r=subprocess.run(['findmnt','-J','--mountpoint',str(mount)],capture_output=True,text=True)
if r.returncode==1:
 if any(mount.iterdir()):raise RuntimeError('Qualification mountpoint is not empty')
 subprocess.run(['mount','-t','nfs4','-o','vers=4.2,proto=tcp,hard,nosuid,nodev',server+':/srv/nfs/vpc',str(mount)],check=True,timeout=45)
 r=subprocess.run(['findmnt','-J','--mountpoint',str(mount)],capture_output=True,text=True,check=True)
elif r.returncode:raise RuntimeError('findmnt failed: '+r.stderr)
fs=json.loads(r.stdout)['filesystems'][0]
if fs['fstype']!='nfs4' or fs['source']!=server+':/srv/nfs/vpc':raise RuntimeError('Unexpected filesystem at qualification mountpoint')
print('NFS mount',json.dumps(fs),flush=True)
q=mount/'qualification'
if phase=='write':
 try:
  fd=os.open(q/f'root-squash-host-{number}',os.O_WRONLY|os.O_CREAT|os.O_EXCL,0o600)
 except PermissionError:print('root_squash enforced',flush=True)
 else:
  os.close(fd);raise RuntimeError('Root unexpectedly created a file in the UID1000-only directory')
os.setgroups([]);os.setgid(1000);os.setuid(1000)
def data(n):return (f'NICo Netris tenant NFS host {n}\n'.encode()*4096)
if phase=='write':
 p=q/f'host-{number}.dat'
 with p.open('wb') as f:f.write(data(number));f.flush();os.fsync(f.fileno())
 if p.read_bytes()!=data(number):raise RuntimeError('Own file readback mismatch')
 print('write/read verified',p.name,len(data(number)),hashlib.sha256(data(number)).hexdigest(),flush=True)
else:
 for n in (1,2):
  b=(q/f'host-{n}.dat').read_bytes()
  if b!=data(n):raise RuntimeError('Cross-host readback mismatch')
  print('cross-host read verified',n,len(b),hashlib.sha256(b).hexdigest(),flush=True)
