#!/usr/bin/env python3
from lab_api import *
admin,tenant=init()
catalog=api('GET','/api/v1/plugin/catalog',admin)
entries=[c for c in catalog if c.get('id')=='solarman-v5-local']
assert len(entries)==1,'signed P048 catalog entry absent'
entry=entries[0]
print('Verified P048 listed from signed Agent catalog', {'id':entry.get('id'),'version':entry.get('version'),'service_identifier':entry.get('service_identifier')})
previous=entry.get('installation')
if previous:
    print('Reusing existing P048 install observation',previous.get('state'));row=previous
    if row.get('state')=='failed':
        raise RuntimeError('Fresh-run installation unexpectedly already failed')
else:
    row=api('POST','/api/v1/plugin/installs',admin,{'plugin_id':'solarman-v5-local','config':{}},headers={'Idempotency-Key':'tp819-lab-p048-install-20261227'})
    print('P048 install accepted')
assert row.get('id')
for i in range(60):
    row=api('GET','/api/v1/plugin/installs/'+row['id'],admin)
    view={k:row.get(k) for k in ('id','plugin_id','state','desired','health','version','generation','op_step','error_code')}
    print('P048 install',view,flush=True)
    if row.get('state')=='enabled':
        save_private('p048-install-evidence.json',view)
        break
    if row.get('state') in ('failed','disabled','error'):
        raise RuntimeError('P048 installation failed: '+str(view))
    time.sleep(5)
else: raise RuntimeError('P048 install deadline reached without enabled status')
