import { readFileSync } from 'node:fs';
const read=p=>readFileSync(p,'utf8');
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const need=(s,t,m)=>{if(!s.includes(t))fail(m||`missing ${t}`)};
const forbid=(s,t,m)=>{if(s.includes(t))fail(m||`forbidden ${t}`)};

const manager=read('frontend/src/app/shell/window-manager/nelvi-window-manager.service.ts');
const shell=read('frontend/src/app/shell/window-shell/nelvi-window-shell.component.html');
const unified=read('frontend/src/app/shell/window-shell/nelvi-window-shell-unified.component.scss');
const files=read('apps/files/ui/files.nxsh');

need(read('frontend/src/app/apps/nexa/nelvi-nexa-components.ts'),"[attr.data-nelvi-window-drag-handle]=\"variant() === \\'desktop\\'",'Desktop toolbar must advertise the explicit window-drag handle contract');
need(shell,'data-nelvi-window-drag-handle="true"','Shell titlebar must be an explicit window-drag handle');
need(manager,"handle?.matches('[data-nelvi-window-drag-handle=\"true\"]')",'Window manager must reject drag attempts from non-handle surfaces');
need(manager,'[draggable="true"]','Native draggable content must be rejected by the central drag guard');
need(unified,'pointer-events:auto','Unified/seamless titlebar must receive pointer input in its chrome region');
need(files,'on:drop={dropDocuments}','Files sidebar drag/drop contract must remain intact');
console.log('Nelvi RC6.54 RUNTIME DRAG ZONES CHECK OK');
