import {readFileSync} from 'node:fs';
const read=p=>readFileSync(p,'utf8');
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const need=(s,t,m)=>{if(!s.includes(t))fail(m||`missing ${t}`)};




const tags=read('frontend/src/app/apps/nexa/nelvi-nexa-components.ts');
for(const token of ["dataTransfer.dropEffect = 'move'",'[attr.draggable]','is-drop-target','(drop)=']) need(tags,token,`drag/drop of the shared tags missing ${token}`);
const files=read('apps/files/ui/files.nxsh');
for(const token of [
  'draggable={row.draggable}',
  'on:drop={dropOnRow}',
  'on:drop={dropHome}',
  'on:drop={dropDocuments}',
  'on:drop={dropImages}',
  'on:drop={dropVideos}',
  'on:drop={dropDownloads}',
  'on:drop={dropMusic}',
  'move("user", "/Dokumente")',
  'nelvi::TryMoveFile',
  'files.selfMove',
  'files.crossScopeMove',
  'subscribeHost(nelvi::FileUpdated'
]) need(files,token,`Files drag/drop program missing ${token}`);

const css=read('frontend/src/app/apps/nexa/styles/nelvi-nexa-drag-drop.scss');
for(const token of ['.is-dragging','.is-drop-target','cursor:default','cursor:move']) need(css,token,`Drag/drop feedback missing ${token}`);
if(css.includes('cursor:grab')||css.includes('cursor:grabbing')) fail('Files drag/drop must not use hand cursors');

console.log('Nelvi RC6.41 FILES DRAG DROP CHECK OK');
