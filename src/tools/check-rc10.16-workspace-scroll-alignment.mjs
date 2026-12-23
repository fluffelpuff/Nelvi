import fs from 'node:fs';

const workspace = ['nelvi-nexa-workspace.scss', 'nelvi-nexa-workspace.2.scss'].map(name => fs.readFileSync(`frontend/src/app/apps/nexa/styles/${name}`, 'utf8')).join('\n');
const fail = message => { throw new Error(message); };

const fullWidth = /\.nx-pane\.variant-detail > \.nx-pane-body > \.nx-stack,[^{}]*\{width:100%;margin:0;/;
if (!fullWidth.test(workspace)) fail('workspace detail content must fill the available pane instead of using a centered max-width container');
if (!workspace.includes('overflow-y:auto;overscroll-behavior:contain;scrollbar-gutter:stable;touch-action:pan-y;')) fail('workspace detail content must remain the vertical scroll viewport');
if (workspace.includes('width:min(680px,calc(100% - 36px))')) fail('legacy 680px centered detail width returned');
if (workspace.includes('width:min(980px,calc(100% - 36px))')) fail('legacy 980px centered wide-detail width returned');
if (workspace.includes('margin:0 auto;padding:14px 0 42px')) fail('workspace scrollbar/content is centered again');
if (!/\.nx-pane-body > \.nx-stack\.variant-content-wide,[^{}]*\{width:100%\}/.test(workspace)) fail('wide content variant must also fill the detail pane');
console.log('OK  RC10.16 workspace content fills pane and scrolls at the pane edge');
