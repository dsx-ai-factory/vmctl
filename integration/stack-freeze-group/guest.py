# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: MIT
import json,pathlib,subprocess,sys
mode,mac,address=sys.argv[1:]
def run(*args):return subprocess.check_output(args,text=True)
link=next(i for i in json.loads(run('ip','-j','link','show')) if i.get('address')==mac)
name=link['ifname']
proof=pathlib.Path('/dev/shm/checkpoint-group-proof')
boot=pathlib.Path('/proc/sys/kernel/random/boot_id').read_text().strip()
if mode=='program':
 run('ip','link','set',name,'up')
 run('ip','addr','replace',address+'/24','dev',name)
 proof.write_text(json.dumps({'boot':boot,'mac':mac,'address':address,'ifindex':link['ifindex']}))
elif mode=='check':
 saved=json.loads(proof.read_text())
 assert saved=={'boot':boot,'mac':mac,'address':address,'ifindex':link['ifindex']},saved
 assert any(a.get('local')==address for i in json.loads(run('ip','-j','addr','show','dev',name)) for a in i['addr_info'])
 print('PASS: restored guest boot ID, RAM proof, interface identity and address')
else:raise ValueError(mode)
