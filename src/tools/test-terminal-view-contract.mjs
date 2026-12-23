import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
const read=p=>readFileSync(p,'utf8');
const host=read('frontend/src/app/apps/nexa/nelvi-nexa-app.component.ts');
const view=read('frontend/src/app/apps/nexa/nelvi-terminal-view.component.ts');
const session=read('frontend/src/app/apps/nexa/nelvi-terminal-session.ts');
test('terminal is registered with managed mode and rejects delegated authority injection',()=>{
  assert.ok(host.includes("permissions?.includes('nelvi.terminal.execute') && runtime.can('nelvi.terminal.execute')"));
  assert.ok(view.includes('export interface NelviTerminalSessionHost'));
  assert.ok(session.includes("owner.ws().request<T>(method, params, { context: owner.context(), timeoutMs })"));
  assert.ok(view.includes('@xterm/xterm'));
  assert.ok(view.includes('this.sendRaw(data)'));
  assert.ok(view.includes('host.open(dimensions.cols,dimensions.rows)'));
  assert.ok(session.includes("terminal.session.action.respond"));
  assert.ok(session.includes("'nelvi.terminal.session'"));
  assert.ok(view.includes('ensureXtermStylesheet()'));
  assert.ok(view.includes('waitForTerminalViewport('));
  assert.ok(view.includes("this.completions.split(',')"));
  for(const disallowed of ['NelviCoreApiService','NelviWebSocketService','requestApi(','commands.execute','fetch(','WebSocket('])
    assert.ok(!view.includes(disallowed),`native terminal must not directly access ${disallowed}`);
});
