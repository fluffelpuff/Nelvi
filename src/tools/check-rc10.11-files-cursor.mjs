import { readFileSync } from 'node:fs';

const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const ok=m=>console.log(`OK  ${m}`);
const read=f=>readFileSync(f,'utf8');
const need=(s,t,m)=>{if(!s.includes(t))fail(m)};
const forbid=(s,t,m)=>{if(s.includes(t))fail(m)};


const css=read('frontend/src/app/apps/nexa/styles/nelvi-nexa-drag-drop.scss');
need(css,'tr[draggable="true"]','file list rows are no longer covered by the cursor contract');
need(css,'.nx-tile[draggable="true"]','file tiles are no longer covered by the cursor contract');
need(css,'{cursor:default}','draggable file entries must use the normal desktop arrow while idle');
need(css,'cursor:move!important','active file drag must use the move cursor');
forbid(css,'cursor:grab','grab hand cursor returned to Files');
forbid(css,'cursor:grabbing','grabbing hand cursor returned to Files');

const globals=read('frontend/src/styles.scss');
forbid(globals,':not([draggable="true"]){cursor:default}','global desktop cursor policy still excludes draggable controls');
need(globals,'summary){cursor:default}','normal desktop cursor rule must also cover draggable buttons');

const fileUi=read('apps/files/ui/files.nxsh');
need(fileUi,'<dropZone acceptsDrop={dragId != ""}','Files must accept dragged entries');
need(fileUi,'<fileList variant="file-details"','Files list view must remain present');
need(fileUi,'<tileGrid variant="file"','Files icon view must remain present');

ok('Files keeps drag/drop while using the normal arrow until an actual move starts');
console.log('\nNelvi RC10.11 FILES CURSOR CHECK OK');
