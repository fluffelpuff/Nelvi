import fs from 'node:fs';
const must=(ok,msg)=>{if(!ok)throw new Error(`RC6.5.3: ${msg}`);};
const css=fs.readFileSync('frontend/src/app/apps/nexa/styles/nelvi-nexa-desktop.scss','utf8');
const files=fs.readFileSync('apps/files/ui/files.nxsh','utf8');
const nexa=fs.readFileSync('frontend/src/app/apps/nexa/nelvi-nexa-components.ts','utf8');
must(css.includes('.nx-toolbar.variant-desktop') && css.includes('user-select:none'),'desktop toolbar is styled as a drag surface');
must(files.includes('variant="desktop">'),'Files uses the desktop drag-capable toolbar');
must(nexa.includes(`[attr.data-nelvi-window-drag-handle]="variant() === \\'desktop\\' ? \\'true\\' : null"`) && nexa.includes('this.frame?.drag(event)'),'Nexa desktop toolbars move their window');
console.log('RC6.5.3 FILES TOOLBAR DRAG CONTRACT OK');
