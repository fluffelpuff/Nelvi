import fs from 'node:fs';
const read=p=>fs.readFileSync(p,'utf8'); const need=(s,t,m)=>{if(!s.includes(t))throw new Error(m)};
const program=read('apps/files/ui/files.nxsh');
for(const t of ['splitView','tileGrid','nelvi::TryCreateFolder','nelvi::UploadFile','files.open-selection','files.shared','files.temp','variant="statusbar"','nelvi::TryListFiles','files.home','files.up','subscribeHost('])need(program,t,`Files explorer program missing ${t}`);
const files=read('backend/internal/server/files.go'); for(const t of ['ParentPath, Name','targetPath := in.Path'])need(files,t,`folder create extension missing ${t}`);
console.log('OK  RC5.1 Finder-inspired Files explorer is wired through Nexa and File Service v1');
