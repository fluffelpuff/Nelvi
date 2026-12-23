// Functional regression tests for malformed keyboard events in Nelvi's shared
// command surfaces. No additional keyboard handling paths are introduced.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const ts = require('typescript');
const root = 'frontend/src/app/ui/commands/';

function signal(initial) {
  let value = initial;
  const read = () => value;
  read.set = next => { value = next; };
  read.update = transform => { value = transform(value); };
  return read;
}

function loadTypeScriptClass(filename, exportName) {
  const source = readFileSync(root + filename, 'utf8');
  const javascript = ts.transpileModule(source, {
    fileName: filename,
    compilerOptions: {
      target: ts.ScriptTarget.ES2022,
      module: ts.ModuleKind.CommonJS,
      experimentalDecorators: true,
    },
  }).outputText;
  const exports = {};
  const context = {
    exports,
    require: id => {
      if (id === '@angular/core') return { Injectable: () => cls => cls, signal };
      throw new Error(`Unexpected runtime import ${id} in ${filename}`);
    },
    Element: class Element {},
  };
  vm.runInNewContext(javascript, context, { filename, timeout: 5000 });
  assert.equal(typeof exports[exportName], 'function');
  return exports[exportName];
}

const Command = loadTypeScriptClass('nelvi-command.service.ts', 'NelviCommandService');
const Overlay = loadTypeScriptClass('nelvi-command-overlay.service.ts', 'NelviCommandOverlayService');
const commands = new Command({ user: () => null, organization: () => null });
const overlays = new Overlay();

function event(key, flags = {}) {
  let prevented = 0;
  let stopped = 0;
  return {
    key, ctrlKey: false, metaKey: false, altKey: false, shiftKey: false,
    target: null,
    preventDefault() { prevented++; },
    stopPropagation() { stopped++; },
    get preventCount() { return prevented; },
    get stopCount() { return stopped; },
    ...flags,
  };
}

for (const key of [undefined, null, '', 42, {}]) {
  const missing = event(key, { ctrlKey: true });
  assert.equal(commands.shortcutFromEvent(missing), '', `command must ignore ${String(key)}`);
  assert.equal(await commands.executeShortcut(undefined, missing), false);
  assert.equal(overlays.handleGlobalShortcut(missing, 'win-1'), false);
  assert.equal(missing.preventCount, 0);
  assert.equal(missing.stopCount, 0);
  assert.equal(overlays.paletteOpen(), false);
}

for (const key of ['Control', 'Meta', 'Alt', 'Shift']) {
  assert.equal(commands.shortcutFromEvent(event(key)), '');
}

assert.equal(commands.shortcutFromEvent(event('k', { ctrlKey: true })), 'Ctrl+K');
assert.equal(commands.shortcutFromEvent(event('p', { metaKey: true, shiftKey: true })), 'Ctrl+Shift+P');
assert.equal(commands.shortcutFromEvent(event('ArrowLeft', { altKey: true })), 'Alt+ArrowLeft');

// The standard Ctrl+K command remains executable after the guard is added.
let executed = 0;
commands.list = () => [{ id: 'test.shortcut', shortcut: 'Ctrl+K', allowInInput: false }];
commands.execute = async () => { executed++; return true; };
const shortcut = event('k', { ctrlKey: true });
assert.equal(await commands.executeShortcut('win-1', shortcut), true);
assert.equal(executed, 1);
assert.equal(shortcut.preventCount, 1);
assert.equal(shortcut.stopCount, 1);

// The palette still opens and closes from standard desktop shortcuts.
const palette = event('k', { metaKey: true });
assert.equal(overlays.handleGlobalShortcut(palette, 'win-1'), true);
assert.equal(overlays.paletteOpen(), true);
assert.equal(palette.preventCount, 1);
assert.equal(palette.stopCount, 1);
const close = event('p', { ctrlKey: true, shiftKey: true });
assert.equal(overlays.handleGlobalShortcut(close, 'win-1'), true);
assert.equal(overlays.paletteOpen(), false);
console.log('Command shortcuts ignore malformed key events; regular shortcuts still work');
