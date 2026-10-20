# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Guest-only runtime VNI growth, invoked with a verified Netris-assigned PROBE_VNI."""
import base64,json,subprocess,time,uuid
k=['microk8s','kubectl']
name='nico-netris-vni-'+uuid.uuid4().hex[:12];ns='nico-system'
def run(args,stdin=None):
 r=subprocess.run(k+args,input=stdin,capture_output=True,text=True,timeout=120)
 if r.returncode:raise RuntimeError('kubectl operation failed: '+' '.join(args[:4])+'; '+r.stderr[:500])
 return r.stdout
def get(kind,name=None,namespace=ns):return json.loads(run(['-n',namespace,'get',kind]+([name] if name else [])+['-o','json']))
def create(obj):run(['create','-f','-'],json.dumps(obj))
for kind in ['job','secret','configmap']:
 rows=get(kind)['items']
 if any(x['metadata']['name']==name for x in rows):raise RuntimeError('Probe resource already exists: '+kind)
pods=get('pods')['items']
images={c['image'] for p in pods for c in p['spec']['containers'] if c['name']=='nico-api'}
if len(images)!=1:raise RuntimeError('Cannot resolve single NICo admin image')
image=images.pop();hostname='nico-api.nico-system.svc.cluster.local'
token=base64.b64decode(get('secret','vaultroottoken','vault')['data']['token']).decode()
cert=json.loads(run(['-n','vault','exec','-i','vault-0','--','sh','-c','read -r VAULT_TOKEN; export VAULT_TOKEN VAULT_SKIP_VERIFY=true; vault write -format=json nicoca/issue/nico-cluster common_name="$1" ttl=1h','_',hostname],token+'\n'))['data']
del token
created=[]
try:
 create({'apiVersion':'v1','kind':'Secret','metadata':{'name':name,'namespace':ns},'type':'Opaque','stringData':{'client.crt':cert['certificate'],'client.key':cert['private_key'],'ca.crt':cert['issuing_ca']}});created.append('secret');del cert
 command='true'
 # Set only when the Netris-assigned VNI has been checked against pool state.
 vni=PROBE_VNI
 volumes=[{'name':'client','secret':{'secretName':name}}];mounts=[{'name':'client','mountPath':'/certs','readOnly':True}]
 if vni is not None:
  if type(vni)is not int or not 1<=vni<=16777215:raise RuntimeError('Invalid probe VNI')
  config=f'[vpc-vni]\ntype="integer"\nranges=[{{start="{vni}",end="{vni+1}",auto_assign=false}}]\n'
  create({'apiVersion':'v1','kind':'ConfigMap','metadata':{'name':name,'namespace':ns},'data':{'grow.toml':config}});created.append('configmap')
  volumes.append({'name':'growth','configMap':{'name':name}});mounts.append({'name':'growth','mountPath':'/growth','readOnly':True})
  command+=' && /opt/carbide/nico-admin-cli resource-pool grow --filename /growth/grow.toml && /opt/carbide/nico-admin-cli resource-pool list'
 env=[{'name':key,'value':value} for key,value in {'API_URL':'https://'+hostname+':1079','ROOT_CA_PATH':'/certs/ca.crt','CLIENT_CERT_PATH':'/certs/client.crt','CLIENT_KEY_PATH':'/certs/client.key'}.items()]
 create({'apiVersion':'batch/v1','kind':'Job','metadata':{'name':name,'namespace':ns},'spec':{'backoffLimit':0,'activeDeadlineSeconds':180,'template':{'spec':{'restartPolicy':'Never','volumes':volumes,'containers':[{'name':'admin','image':image,'imagePullPolicy':'IfNotPresent','command':['/bin/sh','-ceu',command],'env':env,'volumeMounts':mounts}]}}}});created.append('job')
 deadline=time.monotonic()+210
 while True:
  status=get('job',name)['status']
  if status.get('succeeded') or status.get('failed'):break
  if time.monotonic()>deadline:raise RuntimeError('NICo admin job timed out')
  time.sleep(3)
 print(run(['-n',ns,'logs','job/'+name]),flush=True)
 if not status.get('succeeded'):raise RuntimeError('NICo admin job failed')
finally:
 for kind in reversed(created):run(['-n',ns,'delete',kind,name,'--wait=true','--timeout=60s'])
 print('Temporary admin resources removed',flush=True)
