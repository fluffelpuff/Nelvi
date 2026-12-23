import fs from 'node:fs';
import path from 'node:path';

const root = path.resolve('frontend/src');
const files = [];
const walk = dir => {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) walk(full);
    else if (/\.(scss|css)$/.test(entry.name)) files.push(full);
  }
};
walk(root);

const forbidden = [];
for (const file of files) {
  const source = fs.readFileSync(file, 'utf8');
  for (const match of source.matchAll(/cursor\s*:\s*(pointer|not-allowed|wait|grab|grabbing)\b/g)) {
    forbidden.push(`${file}:${match.index}:${match[0]}`);
  }
}
if (forbidden.length) throw new Error(`desktop cursor policy violated:\n${forbidden.join('\n')}`);

const shell = fs.readFileSync('frontend/src/app/shell/window-shell/nelvi-window-shell.component.scss', 'utf8');
for (const cursor of ['ns-resize','ew-resize','nesw-resize','nwse-resize']) {
  if (!shell.includes(`cursor:${cursor}`)) throw new Error(`missing resize cursor ${cursor}`);
}
const drag = fs.readFileSync('frontend/src/app/apps/nexa/styles/nelvi-nexa-drag-drop.scss', 'utf8');
if (!drag.includes('cursor:default')) throw new Error('draggable file entries must retain the normal desktop cursor');
if (!drag.includes('cursor:move')) throw new Error('active file moves must expose the OS move cursor');
const globals = fs.readFileSync('frontend/src/styles.scss', 'utf8');
if (!globals.includes('RC8.8 desktop cursor policy')) throw new Error('global desktop cursor policy missing');
if (!globals.includes('cursor:text')) throw new Error('text selection cursor should remain OS-native');
console.log('RC8.8 desktop cursor policy contract passed');
