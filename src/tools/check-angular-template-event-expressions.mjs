import assert from 'node:assert/strict';
import {readFileSync, readdirSync} from 'node:fs';
import path from 'node:path';

// Angular template event handlers do not accept lambda declarations. JS callbacks
// in component TypeScript are fine; only (event)="..." in Angular templates is checked.
export function invalidEventBindings(template) {
  const invalid = [];
  const eventBinding = /\([\w.:-]+\)\s*=\s*(["'])([\s\S]*?)\1/g;
  for (const match of template.matchAll(eventBinding)) {
    if (/=>/.test(match[2])) invalid.push({event: match[0], expression: match[2]});
  }
  return invalid;
}

function walk(directory) {
  const result = [];
  for (const item of readdirSync(directory, {withFileTypes:true})) {
    const full = path.join(directory,item.name);
    if (item.isDirectory()) result.push(...walk(full));
    else if (item.isFile() && (item.name.endsWith('.component.ts') || item.name.endsWith('.html'))) result.push(full);
  }
  return result;
}

export function checkAngularEventExpressions(root = path.join('frontend','src')) {
  let checked = 0;
  for (const file of walk(root)) {
    const source = readFileSync(file,'utf8');
    // TS component decorators with inline template use backtick strings; no full
    // TypeScript AST required. Non-template TS methods are deliberately excluded.
    const templates = file.endsWith('.html') ? [source] :
      [...source.matchAll(/\btemplate\s*:\s*`([\s\S]*?)`/g)].map(match => match[1]);
    for (const template of templates) {
      checked++;
      const invalid = invalidEventBindings(template);
      assert.equal(invalid.length, 0, `${file}: Angular event binding cannot contain =>: ${JSON.stringify(invalid)}`);
    }
  }
  return checked;
}

if (process.argv[1]?.endsWith('check-angular-template-event-expressions.mjs')) {
  if (process.argv.includes('--self-test')) {
    assert.equal(invalidEventBindings(`<button (click)="drawerOpen.update(v => !v)">`).length, 1);
    assert.equal(invalidEventBindings(`<button (click)="pickerOpen.update(v=>!v)">`).length, 1);
    assert.equal(invalidEventBindings(`<button (click)="togglePicker()">`).length, 0);
    assert.equal(invalidEventBindings(`<button (click)="onOpen(1)">`).length, 0);
    console.log('OK  Angular event-binding negative and positive fixture tests');
  } else console.log(`OK  ${checkAngularEventExpressions()} Angular templates have no inline event-handler lambdas`);
}
