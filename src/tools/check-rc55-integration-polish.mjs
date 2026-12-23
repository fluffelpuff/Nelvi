import fs from 'node:fs';
const read=p=>fs.readFileSync(p,'utf8'); const need=(s,n,m)=>{if(!s.includes(n))throw new Error(m)};
if(!/^\d{2}\.\d{2}\.\d{1,3}\.\d{6}[1-9]\d*$/.test(read('../VERSION').trim()))throw new Error('VERSION is not a dated development release');
const catalog=read('apps/admin-center/ui/packages.nxsh'), sources=read('apps/admin-center/ui/repositories.nxsh'), methods=read('backend/internal/server/method_registry.go'), repo=read('backend/internal/repository/service.go');
for(const x of ['TryRepositoryCatalog','TryInstallFromRepository'])need(catalog,`nelvi::${x}(`,'Admin Center catalog missing '+x);
for(const x of ['TryListRepositories','TryAddRepository','TryRefreshRepository','TryRemoveRepository'])need(sources,`nelvi::${x}(`,'Admin Center repositories missing '+x);
for(const x of ['repositories.list','repositories.catalog','repositories.add','repositories.refresh','repositories.remove','repositories.install'])need(methods,x,'method registry missing '+x);
need(repo,'nelvi-default','default repository missing');need(repo,'nelvi.repository/v1','repository schema missing');
console.log('OK  RC5.5 repository/catalog and standard-app shell integration are present');
