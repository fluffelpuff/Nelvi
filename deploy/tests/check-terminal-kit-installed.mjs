#!/usr/bin/env node
// Run only after installing deploy/package.json from npm.
import {strict as assert} from 'node:assert';
import {terminalKit} from '../lib/nelvi-terminal-kit.mjs';
const kit=terminalKit();
assert.equal(typeof kit.terminal,'function');
assert.equal(typeof kit.ScreenBuffer,'function');
assert.equal(typeof kit.createTerminal,'function');
assert.equal(typeof kit.terminal.grabInput,'function');
assert.equal(typeof kit.terminal.fullscreen,'function');
console.log('OK installed Terminal-Kit exports ScreenBuffer, input and fullscreen APIs');
