import fs from 'node:fs';

const read = file => fs.readFileSync(file, 'utf8');
const expect = (value, message) => { if (!value) throw new Error(`RC8.10 contract failed: ${message}`); };

const overlay = read('frontend/src/app/ui/commands/nelvi-command-overlay.component.ts');
const ribbon = read('frontend/src/app/ui/ribbon/nelvi-ribbon.component.html');
const styles = read('frontend/src/styles.scss');

expect(!overlay.includes('[disabled]="!command.enabled||command.busy"'), 'command overlay must not disable controls for transient busy state');
expect(!ribbon.includes('[disabled]="!command.enabled||command.busy"'), 'ribbon must not disable controls for transient busy state');
expect(styles.includes('[aria-busy="true"]){cursor:default!important}'), 'busy controls must retain the normal desktop cursor');

console.log('RC8.10 transient busy cursor contract OK');
