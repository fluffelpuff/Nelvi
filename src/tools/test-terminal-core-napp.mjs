import assert from 'node:assert/strict';
import {readFileSync, existsSync} from 'node:fs';
import test from 'node:test';
const read=p=>readFileSync(p,'utf8');
const app=JSON.parse(read('apps/terminal/app.json'));
const program=read('apps/terminal/ui/terminal.nxsh');
test('terminal NAPP embeds the managed terminal view',()=>{
  assert.equal(app.id,'nelvi.terminal');
  assert.equal(app.launchPermission,'nelvi.terminal.execute');
  assert.ok(app.permissions.includes('nelvi.terminal.execute'));
  assert.equal(app.windows[0].controller,undefined);
  assert.match(program,/<terminalView[^>]+managed=\{true\}/);
  assert.doesNotMatch(program,/nelvi::|on:input/);
  assert.match(read('backend/internal/coreapps/registry/registry.go'),/"nelvi\.terminal"/);
  assert.match(read('tools/build-core-app-artifacts.mjs'),/'repo-apps'/);
  assert.doesNotMatch(read('frontend/src/app/shell/workspace/nelvi-workspace.component.html'),/nelvi-terminal-window/);
});
test('terminal NAPP launches multiple independent Bash PTYs through the trusted Controller',()=>{
  assert.equal(app.singleInstance,false);
  assert.equal(app.windows[0].singleton,false);
  assert.match(read('backend/internal/server/terminal_sessions.go'),/terminal\.session\.open/);
  assert.match(read('backend/internal/server/terminal_sessions.go'),/terminal\.session\.resize/);
  const terminalImage=read('../docker/terminal-runtime/Dockerfile');
  assert.match(terminalImage,/USER 65532:65532/);
  assert.match(terminalImage,/ENTRYPOINT \["\/nelvi\/nelvi-terminal-agent"\]/);
  assert.match(read('backend/internal/servicecontroller/terminal.go'),/"--network", "none"/);
  assert.match(read('backend/internal/servicecontroller/terminal.go'),/"--read-only"/);
});
