// Tests the Nexa host layer without a VM: JSON <-> Nexa values, the nelvi:: function table and nexa-release.json.
// Run from src/.
import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, readdirSync, writeFileSync, rmSync, existsSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const require = createRequire(import.meta.url);
const ts = require('typescript');
const dir = mkdtempSync(path.join(tmpdir(), 'nelvi-nexa-'));
try {
  const source = 'frontend/src/app/apps/nexa';
  for (const name of ['nelvi-nexa-values', 'nelvi-nexa-api.generated', 'nelvi-nexa-compose', 'nelvi-nexa-host', 'nelvi-nexa-bridge', 'nelvi-nexa-window-host']) {
    const js = ts.transpileModule(readFileSync(`${source}/${name}.ts`, 'utf8'), { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ES2022 } }).outputText;
    writeFileSync(path.join(dir, `${name}.js`), js.replace(/from '(\.\/[^']+)'/g, "from '$1.js'"));
  }
  writeFileSync(path.join(dir, 'package.json'), '{"type":"module"}');
  const values = await import(pathToFileURL(path.join(dir, 'nelvi-nexa-values.js')));
  const host = await import(pathToFileURL(path.join(dir, 'nelvi-nexa-host.js')));
  const api = await import(pathToFileURL(path.join(dir, 'nelvi-nexa-api.generated.js')));

  // Wire type text
  const t = values.parseNexaType('[]struct(User,id:string,tags:[]string,age:?int,meta:map[string]int)');
  assert.equal(t.kind, 'array');
  assert.deepEqual(t.item.fields.map(f => f.name), ['id', 'tags', 'age', 'meta']);
  assert.throws(() => values.parseNexaType('struct(User,id:string'), /expected/);
  assert.throws(() => values.parseNexaType('widget'), /unknown type/);

  // JSON -> value: extra fields dropped, missing and null become zero values, free-form data becomes text
  const user = values.parseNexaType('struct(User,id:string,tags:[]string,age:?int,count:int,on:bool,note:string,meta:map[string]int)');
  const data = values.fromJson(user, { id: 'u1', tags: ['a', 'b'], age: null, count: 7, extra: 'ignored', note: { free: 1 }, meta: { zeta: 2, alpha: 1 } });
  assert.deepEqual(data, ['u1', ['a', 'b'], null, 7n, false, '{"free":1}', [['alpha', 1n], ['zeta', 2n]]]);
  assert.deepEqual(values.fromJson(user, null), ['', [], null, 0n, false, '', []]);
  assert.deepEqual(values.fromJson(values.parseNexaType('?int'), 3), { some: 3n });
  assert.deepEqual(values.fromJson(values.parseNexaType('map[byte]string'), { 7: 'b', '-3': 'a' }), [[0, 'a'], [7, 'b']], 'byte keys ascend by value');
  assert.deepEqual(values.fromJson(values.parseNexaType('map[bool]string'), { true: 'on', false: 'off' }), [[false, 'off'], [true, 'on']], 'bool keys ascend');

  // value -> JSON
  const back = values.toJson(user, data);
  assert.deepEqual(back, { id: 'u1', tags: ['a', 'b'], age: null, count: 7, on: false, note: '{"free":1}', meta: { alpha: 1, zeta: 2 } });
  assert.equal(values.toJson(values.parseNexaType('int'), 2n ** 60n), (2n ** 60n).toString());

  // Every declared function resolves, and its types are valid wire types
  assert.equal(Object.keys(api.NELVI_NEXA_FUNCTIONS).length, 206);
  for (const [name, def] of Object.entries(api.NELVI_NEXA_FUNCTIONS)) {
    host.resolveType(def.result);
    for (const arg of def.args) host.resolveType(arg);
    assert.match(def.method, /^[a-z][a-z0-9.-]*$/, name);
  }

  // Handlers: a scalar argument uses its key, a request struct is flattened, auth.session is unwrapped
  const calls = [];
  const answers = { 'auth.session': { user: { id: 'u1', username: 'admin', enabled: true, unknown: 1 }, session: {} } };
  const fake = { requestApi: async (method, params) => { calls.push([method, params]); return answers[method] ?? {}; } };
  const fns = host.nelviNexaFunctions(fake);
  const current = await fns['nelvi::CurrentUser']({ args: [] }, new AbortController().signal);
  assert.match(current.type, /^struct\(PublicUser,id:string,/);
  assert.equal(current.value[0], 'u1');
  assert.deepEqual(calls[0], ['auth.session', {}]);
  // The Try twin keeps the program running when the Core rejects a call
  const failing = host.nelviNexaFunctions({ requestApi: async () => { throw new Error('denied'); } });
  const tried = await failing['nelvi::TryCurrentUser']({ args: [] }, new AbortController().signal);
  assert.match(tried.type, /^\(struct\(PublicUser,.*\),error\)$/);
  assert.equal(tried.value[1], 'denied');
  assert.equal(tried.value[0][0], '');
  await assert.rejects(failing['nelvi::CurrentUser']({ args: [] }, new AbortController().signal), /denied/);
  const okTried = await fns['nelvi::TryCurrentUser']({ args: [] }, new AbortController().signal);
  assert.equal(okTried.value[1], null);
  assert.equal(okTried.value[0][0], 'u1');
  calls.pop();
  // Unset plain fields are left out (the Core rejects unknown ones); optional fields and lists stay
  const sent = [];
  const recording = host.nelviNexaFunctions({ requestApi: async (method, params) => { sent.push(params); return {}; } });
  const struct = name => host.resolveType(name);
  const encode = (name, json) => ({ type: struct(name).text, value: values.fromJson(struct(name).type, json) });
  await recording['nelvi::ListFiles']({ args: [encode('ListFilesRequest', { scope: 'user', path: '/Musik' })] }, new AbortController().signal);
  assert.deepEqual(sent.pop(), { scope: 'user', path: '/Musik' });
  await recording['nelvi::UpdateOrganization']({ args: [encode('UpdateOrganizationRequest', { id: 'o1', enabled: false })] }, new AbortController().signal);
  assert.deepEqual(sent.pop(), { id: 'o1', enabled: false });
  await recording['nelvi::UpdateGroup']({ args: [encode('UpdateGroupRequest', { id: 'g1', memberGroupIds: [] })] }, new AbortController().signal);
  assert.deepEqual(sent.pop().memberGroupIds, []);
  // Entities: free data travels as JSON text and reaches the Core as an object; `type_` is its `type`
  const entity = { id: 'e1', type: 'crm.customer', data: { name: 'Ada', tags: [1] }, revision: 2, createdAt: '', updatedAt: '' };
  const entityHost = host.nelviNexaFunctions({ requestApi: async (method, params) => { sent.push([method, params]); return entity; } });
  const created = await entityHost['nelvi::CreateEntity']({ args: [encode('CreateEntityRequest', { type: 'crm.customer', data: JSON.stringify(entity.data) })] }, new AbortController().signal);
  assert.deepEqual(sent.pop(), ['entities.create', { type: 'crm.customer', data: entity.data }]);
  assert.deepEqual(values.toJson(struct('EntityRecord').type, created.value), { ...entity, data: JSON.stringify(entity.data) });
  await entityHost['nelvi::UpdateEntity']({ args: [encode('UpdateEntityRequest', { type: 'crm.customer', id: 'e1', data: '{}', expectedRevision: 2 })] }, new AbortController().signal);
  assert.deepEqual(sent.pop(), ['entities.update', { type: 'crm.customer', id: 'e1', data: {}, expectedRevision: 2 }]);
  await assert.rejects(entityHost['nelvi::CreateEntity']({ args: [encode('CreateEntityRequest', { type: 'crm.customer', data: '[1]' })] }, new AbortController().signal), /NEXA_JSON_NOT_AN_OBJECT/);
  // Compose: a page tree reaches the program as one list and returns to the Core unchanged
  const composeDocument = {
    version: 3,
    nodes: [
      { type: 'section', template: 'section.wide', children: [
        { type: 'heading', text: 'Zeile 1\nZeile 2', level: 1 },
        { type: 'layout', template: 'layout.grid', columns: 2, children: [{ type: 'card', template: 'card.default', children: [] }, { type: 'text', text: 'B', visibleWhen: 'open' }] },
      ] },
      { type: 'button', label: 'Los', action: 'go' },
      { type: 'app', template: 'app.inline', display: 'inline', appId: 'nelvi.demo', visitorRegistrationAllowed: false, entityForm: { entityType: 'a.b', title: 'T', fields: [{ key: 'k', label: 'K', kind: 'text', required: false }], showList: true, allowEdit: false, allowDelete: false } },
      { type: 'fragment', fragment: 'fragment.hero', overrides: { '0.text': 'X' } },
    ],
    logic: { state: { open: true, count: 0, name: '' }, actions: { go: [{ type: 'toggle', key: 'open' }, { type: 'increment', key: 'count', amount: 2 }, { type: 'set', key: 'name', value: 'x' }] } },
  };
  const composeTemplates = { buttonPrimary: { background: '#111111', foreground: '#ffffff', radius: 0, paddingX: 4, paddingY: 4, fontWeight: 400, hover: 'none' }, registry: { 'text.a': { kind: 'text', extends: '', preset: 'muted' } }, fragments: { 'fragment.hero': { name: 'Hero', root: composeDocument.nodes[0] } } };
  const composeCalls = [];
  const composeHost = host.nelviNexaFunctions({ requestApi: async (method, params) => { composeCalls.push([method, params]); return method === 'compose.pages.list' ? { items: [{ id: 'p1', document: composeDocument }] } : method === 'compose.sites.get' ? { id: 's1', templates: composeTemplates } : composeTemplates; } });
  const pages = await composeHost['nelvi::ListComposePages']({ args: [{ type: 'string', value: 's1' }] }, new AbortController().signal);
  assert.deepEqual(composeCalls.pop(), ['compose.pages.list', { siteId: 's1' }]);
  const [page] = values.toJson(struct('ComposePageList').type, pages.value).items;
  assert.deepEqual(page.document.nodes.map(node => [node.depth, node.type]), [[0, 'section'], [1, 'heading'], [1, 'layout'], [2, 'card'], [2, 'text'], [0, 'button'], [0, 'app'], [0, 'fragment']]);
  assert.deepEqual(page.document.steps.map(step => step.value), ['', '2', 'x']);
  await composeHost['nelvi::UpdateComposePage']({ args: [encode('UpdateComposePageRequest', { siteId: 's1', pageId: 'p1', title: 'T', expectedRevision: 4, document: page.document })] }, new AbortController().signal);
  assert.deepEqual(composeCalls.pop(), ['compose.pages.update', { siteId: 's1', pageId: 'p1', title: 'T', expectedRevision: 4, document: composeDocument }]);
  const composeSite = values.toJson(struct('ComposeSite').type, (await composeHost['nelvi::GetComposeSite']({ args: [{ type: 'string', value: 's1' }] }, new AbortController().signal)).value);
  const composeResolved = values.toJson(struct('ComposeTemplates').type, (await composeHost['nelvi::ResolveComposeTemplates']({ args: [{ type: 'string', value: 's1' }] }, new AbortController().signal)).value);
  assert.deepEqual(composeResolved, composeSite.templates);
  await composeHost['nelvi::UpdateComposeSiteTemplates']({ args: [encode('UpdateComposeSiteTemplatesRequest', { siteId: 's1', expectedRevision: 2, templates: composeSite.templates })] }, new AbortController().signal);
  assert.deepEqual(composeCalls.pop()[1].templates, composeTemplates);
  for (const name of ['CreateOrganization', 'ArchiveOrganization', 'DeleteOrganization', 'UpdateOrganizationBranding', 'SetOrganizationStorage']) {
    assert.ok(!api.NELVI_NEXA_STRUCTS[`${name}Request`].some(([field]) => field === 'organizationId'), `${name} has no organizationId`);
  }
  const nxshText = readFileSync('sdk/nexa/nelvi.nxsh', 'utf8');
  for (const name of Object.keys(api.NELVI_NEXA_FUNCTIONS)) assert.ok(nxshText.includes(`function nelvi::Try${name.slice(7)}(`), `${name} has no Try twin`);
  const scalar = Object.entries(api.NELVI_NEXA_FUNCTIONS).find(([, d]) => d.key);
  assert.ok(scalar, 'a function with a scalar argument exists');
  const argType = host.resolveType(scalar[1].args[0]);
  await fns[scalar[0]]({ args: [{ type: argType.text, value: argType.type.kind === 'string' ? 'abc' : 1n }] }, new AbortController().signal);
  assert.deepEqual(calls[1], [scalar[1].method, { [scalar[1].key]: argType.type.kind === 'string' ? 'abc' : 1 }]);

  // Shell bridges: every declared function has a handler, tones and parameters are checked
  const bridge = await import(pathToFileURL(path.join(dir, 'nelvi-nexa-bridge.js')));
  const hostMod = await import(pathToFileURL(path.join(dir, 'nelvi-nexa-window-host.js')));
  const shellCalls = [];
  const shell = {
    previewAppearance: (field, value) => { shellCalls.push(['preview', field, value]); },
    applySettings: async answer => { shellCalls.push(['apply', answer]); },
    openWindow: (type, parameters) => { shellCalls.push(['open', type, parameters]); return 'w1'; },
    openSystemSurface: (a, b, c) => { shellCalls.push(['surface', a, b, c]); return undefined; },
    setWindowTitle: title => shellCalls.push(['title', title]),
    closeWindow: async () => true,
    notify: (message, tone) => shellCalls.push(['notify', message, tone]),
    setCommand: command => shellCalls.push(['command', command]),
    pickFiles: async options => (options.cancel ? null : [{ id: 'f1', name: 'a.txt', kind: 'file' }]),
    openFile: (file, parameters) => (file.id ? 'w9' : undefined),
    uploadFile: async (accept, scope, path, unique) => (accept.includes('.none') ? null : { id: 'up1', name: 'a.napp' }),
    patchCommand: (id, patch) => shellCalls.push(['patch', id, patch]),
    setChrome: (mode, width, has) => shellCalls.push(['chrome', mode, width, has]),
    setStatus: (text, tone) => shellCalls.push(['status', text, tone]),
    setUnsaved: unsaved => shellCalls.push(['unsaved', unsaved]),
    translate: (key, parameters) => `${key}:${JSON.stringify(parameters)}`,
    locale: () => 'de',
  };
  const bridges = bridge.nelviNexaBridgeFunctions(() => shell);
  assert.deepEqual(Object.keys(bridges).sort(), Object.keys(api.NELVI_NEXA_BRIDGES).sort());
  const preview = bridges['nelvi::PreviewAppearance'];
  shellCalls.length = 0;
  await preview({ args: [{ value: 'accentColor' }, { value: '#267bca' }] }, new AbortController().signal);
  assert.deepEqual(shellCalls, [['preview', 'accentColor', '#267bca']]);
  await assert.rejects(async () => preview({ args: [{ value: 'theme' }, { value: 'dark' }] }, new AbortController().signal), /Invalid appearance field/);
  shellCalls.length = 0;
  const abort = new AbortController().signal;
  const str = value => ({ type: 'string', value });
  assert.equal(await bridges['nelvi::Notify']({ args: [str('hi'), str('bogus')] }, abort), undefined);
  await bridges['nelvi::Notify']({ args: [str('hi'), str('error')] }, abort);
  assert.deepEqual(shellCalls.slice(0, 2), [['notify', 'hi', 'info'], ['notify', 'hi', 'error']]);
  assert.deepEqual(await bridges['nelvi::OpenWindow']({ args: [str('editor'), str('{"id":"a"}')] }, abort), { type: 'string', value: 'w1' });
  assert.deepEqual(shellCalls[2], ['open', 'editor', { id: 'a' }]);
  assert.deepEqual(await bridges['nelvi::OpenSystemSurface']({ args: [str('s'), str('u'), str('i')] }, abort), { type: 'string', value: '' });
  assert.throws(() => bridges['nelvi::OpenWindow']({ args: [str('editor'), str('[1]')] }, abort), /JSON object/);
  assert.throws(() => bridges['nelvi::OpenWindow']({ args: [str('editor'), str('{"a":"' + 'x'.repeat(70000) + '"}')] }, abort), /too large/);
  assert.deepEqual(await bridges['nelvi::CloseWindow']({ args: [] }, abort), { type: 'bool', value: true });
  assert.deepEqual(await bridges['nelvi::Translate']({ args: [str('k'), str('')] }, abort), { type: 'string', value: 'k:{}' });
  assert.deepEqual(await bridges['nelvi::Locale']({ args: [] }, abort), { type: 'string', value: 'de' });
  const callsBefore = shellCalls.length;
  assert.equal(await bridges['nelvi::SetCommand']({ args: [str('app.run'), str('Run'), str(''), str('play'), str('App'), str('Ctrl+R'), { type: 'bool', value: true }] }, abort), undefined);
  assert.deepEqual(shellCalls[callsBefore], ['command', { id: 'app.run', label: 'Run', description: '', icon: 'play', category: 'App', shortcut: 'Ctrl+R', contextMenu: true }]);
  assert.throws(() => bridges['nelvi::SetCommand']({ args: [str('Bad Id'), str(''), str(''), str(''), str(''), str(''), { type: 'bool', value: false }] }, abort), /Invalid command id/);
  assert.deepEqual(await bridges['nelvi::PickFiles']({ args: [str('{"multiple":true}')] }, abort), { type: 'string', value: '[{"id":"f1","name":"a.txt","kind":"file"}]' });
  assert.deepEqual(await bridges['nelvi::PickFiles']({ args: [str('{"cancel":true}')] }, abort), { type: 'string', value: '' });
  assert.deepEqual(await bridges['nelvi::OpenFile']({ args: [str('{"id":"f1"}'), str('')] }, abort), { type: 'string', value: 'w9' });
  assert.deepEqual(await bridges['nelvi::UploadFile']({ args: [str('.napp, .nbundle'), str('temp'), str('/{name}'), { type: 'bool', value: true }, str('')] }, abort), { type: 'string', value: 'up1\na.napp' });
  assert.deepEqual(await bridges['nelvi::UploadFile']({ args: [str('.none'), str('temp'), str('/'), { type: 'bool', value: false }, str('')] }, abort), { type: 'string', value: '' });
  await assert.rejects(async () => bridges['nelvi::UploadFile']({ args: [str(''), str('external'), str('/'), { type: 'bool', value: false }, str('')] }, abort), /Storage source is missing/);
  await assert.rejects(async () => bridges['nelvi::UploadFile']({ args: [str(''), str('bogus'), str('/'), { type: 'bool', value: false }, str('')] }, abort), /Invalid upload scope/);
  const patchAt = shellCalls.length;
  await bridges['nelvi::SetCommandState']({ args: [str('app.run'), { type: 'bool', value: true }, { type: 'bool', value: false }, { type: 'bool', value: true }, { type: 'bool', value: false }] }, abort);
  await bridges['nelvi::SetCommandKind']({ args: [str('app.run'), str('toggle'), str('go\nstart\n')] }, abort);
  assert.deepEqual(shellCalls.slice(patchAt), [['patch', 'app.run', { visible: true, enabled: false, checked: true, busy: false }], ['patch', 'app.run', { kind: 'toggle', keywords: ['go', 'start'] }]]);
  assert.throws(() => bridges['nelvi::SetCommandKind']({ args: [str('app.run'), str('dropdown'), str('')] }, abort), /Invalid command kind/);
  const chromeAt = shellCalls.length;
  await bridges['nelvi::SetChrome']({ args: [str('frame'), str('200px'), { type: 'bool', value: true }] }, abort);
  await bridges['nelvi::SetStatus']({ args: [str('Ready'), str('bogus')] }, abort);
  await bridges['nelvi::SetStatus']({ args: [str('Bad'), str('danger')] }, abort);
  await bridges['nelvi::SetUnsaved']({ args: [{ type: 'bool', value: true }] }, abort);
  await bridges['nelvi::SetUnsaved']({ args: [{ type: 'bool', value: false }] }, abort);
  assert.deepEqual(shellCalls.slice(chromeAt), [['chrome', 'frame', '200px', true], ['status', 'Ready', 'default'], ['status', 'Bad', 'danger'], ['unsaved', true], ['unsaved', false]]);
  assert.throws(() => bridges['nelvi::SetChrome']({ args: [str('wild'), str(''), { type: 'bool', value: false }] }, abort), /Invalid window chrome/);
  assert.ok(readFileSync('sdk/nexa/nelvi.nxsh', 'utf8').includes('event nelvi::CommandInvoked(string)'), 'the command event is declared');

  // Window host: only methods the contract marks app-callable, only events the app may see
  const topics = new Map();
  let allowEvents = true;
  let commandListener;
  let localeListener;
  const requests = [];
  const windowHost = hostMod.createNelviNexaWindowHost({
    request: async (method, params) => { requests.push([method, params]); return { ok: true }; },
    apiMethods: new Set(['files.list']),
    on: (topic, listener) => { topics.set(topic, listener); return () => topics.delete(topic); },
    canForwardEvent: () => allowEvents,
    onCommand: listener => { commandListener = listener; return () => { commandListener = undefined; }; },
    onLocale: listener => { localeListener = listener; return () => { localeListener = undefined; }; },
    shell,
  });
  assert.deepEqual(await windowHost.requestApi('files.list', { a: 1 }), { ok: true });
  await assert.rejects(windowHost.requestApi('users.delete', {}), error => error.code === 'NEXA_METHOD_NOT_ALLOWED');
  assert.equal(requests.length, 1);
  let delivered = 0;
  const off = windowHost.subscribeEvent('nelvi.file.created', () => { delivered++; });
  topics.get('nelvi.file.created')({}, {});
  allowEvents = false;
  topics.get('nelvi.file.created')({}, {});
  assert.equal(delivered, 1);
  off();
  assert.equal(topics.size, 0);
  const commandsSeen = [];
  const offCommand = windowHost.subscribeCommand(id => commandsSeen.push(id));
  commandListener('app.run');
  offCommand();
  assert.deepEqual(commandsSeen, ['app.run']);
  assert.equal(commandListener, undefined);
  const methods = await hostMod.loadAppCallableMethods(async () => ({ methods: [{ name: 'a', appCallable: true }, { name: 'b', appCallable: false }, { appCallable: true }] }));
  assert.deepEqual([...methods], ['a']);

  // The language of the Shell is not a Core topic; the window tells the program itself
  let relocalized = 0;
  const offLocale = windowHost.subscribeEvent('nelvi.locale.changed', () => { relocalized++; });
  assert.equal(topics.size, 0, 'no Core subscription for the Shell language');
  localeListener();
  offLocale();
  assert.equal(relocalized, 1);
  assert.equal(localeListener, undefined);

  // Saved settings become the Shell's appearance and language before the program gets the answer
  const saving = hostMod.createNelviNexaWindowHost({
    request: async method => ({ from: method }), apiMethods: new Set(['settings.update', 'settings.get', 'wallpapers.unsplash.select']),
    on: () => () => undefined, canForwardEvent: () => true, onCommand: () => () => undefined, onLocale: () => () => undefined, shell,
  });
  shellCalls.length = 0;
  await saving.requestApi('settings.get', {});
  await saving.requestApi('settings.update', {});
  await saving.requestApi('wallpapers.unsplash.select', { photoId: 'p' });
  assert.deepEqual(shellCalls, [['apply', { from: 'settings.update' }], ['apply', { from: 'wallpapers.unsplash.select' }]]);

  // An installation that goes on in the background is a result, every other failure stays one
  const installing = hostMod.createNelviNexaWindowHost({
    request: async method => { throw Object.assign(new Error(method), { code: method === 'repositories.remove' ? 'NATIVE_INSTALL_PENDING' : method === 'nar.installations.rollback' ? 'CONFLICT' : 'NATIVE_INSTALL_PENDING' }); },
    apiMethods: new Set(['repositories.install', 'repositories.remove', 'nar.installations.rollback']),
    on: () => () => undefined, canForwardEvent: () => true, onCommand: () => () => undefined, onLocale: () => () => undefined, shell,
  });
  assert.deepEqual(await installing.requestApi('repositories.install', {}), { nativeInstallPending: true });
  await assert.rejects(installing.requestApi('repositories.remove', {}), /repositories.remove/);
  await assert.rejects(installing.requestApi('nar.installations.rollback', {}), /rollback/);

  // A program has no close hook: the window host gives back the Core subscriptions it holds
  const held = [];
  let next = 0;
  const holder = hostMod.createNelviNexaWindowHost({
    request: async (method, params) => { held.push([method, params]); return method === 'system.performance.subscribe' ? { subscriptionId: `p${++next}` } : {}; },
    apiMethods: new Set(['system.performance.subscribe', 'system.performance.unsubscribe']),
    on: () => () => undefined, canForwardEvent: () => true, onCommand: () => () => undefined, onLocale: () => () => undefined, shell,
  });
  await holder.requestApi('system.performance.subscribe', {});
  await holder.requestApi('system.performance.subscribe', {});
  await holder.requestApi('system.performance.unsubscribe', { subscriptionId: 'p1' });
  held.length = 0;
  holder.dispose();
  assert.deepEqual(held, [['system.performance.unsubscribe', { subscriptionId: 'p2' }]]);
  await holder.requestApi('system.performance.subscribe', {});
  assert.deepEqual(held.at(-1), ['system.performance.unsubscribe', { subscriptionId: 'p3' }], 'an answer after the window closed is given back at once');

  // The registry of the tags and the Angular components agree
  const registry = readFileSync('sdk/nexa/nelvi-ui.nxsh', 'utf8');
  const componentsSource = readFileSync(`${source}/nelvi-nexa-components.ts`, 'utf8');
  const classes = new Map([...`${componentsSource}\n${readFileSync(`${source}/nelvi-compose-visual.component.ts`, 'utf8')}`.matchAll(/export class (\w+) \{([\s\S]*?)\}\n/g)].map(m => [m[1], m[2]]));
  const mapping = new Map([...componentsSource.slice(componentsSource.indexOf('NELVI_NEXA_UI_COMPONENTS')).matchAll(/(\w+): (Nelvi\w+Component)/g)].filter(m => classes.has(m[2])).map(m => [m[1], m[2]]));
  const declared = [...registry.matchAll(/component (\w+)\(([^)]*)\) \{\}|component (\w+)\(([^)]*)\) \{\n([\s\S]*?)\n\t\}/g)];
  assert.ok(declared.length >= 10);
  for (const m of declared) {
    const name = m[1] ?? m[3];
    const properties = (m[2] ?? m[4]).split(',').map(x => x.trim().split(/\s+/)[1]).filter(Boolean);
    const body = classes.get(mapping.get(name) ?? '');
    assert.ok(body, `component ${name} has an Angular class`);
    for (const property of properties) assert.match(body, new RegExp(`readonly ${property} = input`), `${name}.${property}`);
    for (const event of [...(m[5] ?? '').matchAll(/event (\w+)\(/g)].map(e => e[1])) assert.match(body, new RegExp(`readonly ${event} = output`), `${name}.${event}`);
  }
  assert.equal(mapping.size, declared.length, 'every registered tag is mapped exactly once');

  const nexac = process.env.NELVI_NEXAC;
  // With a compiler (NELVI_NEXAC=/path/to/nexac) every Nexa application must compile against the declarations
  if (nexac) {
    for (const app of readdirSync('apps')) {
      const dirUi = `apps/${app}/ui`;
      if (!existsSync(dirUi)) continue;
      const sources = readdirSync(dirUi).filter(f => f.endsWith('.nxsh')).map(f => `${dirUi}/${f}`);
      if (!sources.length) continue;
      const out = path.join(dir, `${app}.nxb`);
      const run = spawnSync(nexac, ['compile', '--out', out, ...sources, 'sdk/nexa/nelvi.nxsh', 'sdk/nexa/nelvi-ui.nxsh', 'sdk/nexa/nelvi-lib.nxsh'], { encoding: 'utf8' });
      assert.equal(run.status, 0, `${app}: ${run.stderr}`);
    }
  } else console.log('NELVI_NEXAC not set: Nexa applications were not compiled');

  // The examples under examples/nexa compile too (they use only the tags and nothing of the Core)
  if (nexac) {
    for (const name of readdirSync('examples/nexa')) {
      const dirUi = `examples/nexa/${name}`;
      const sources = readdirSync(dirUi).filter(f => f.endsWith('.nxsh')).map(f => `${dirUi}/${f}`);
      const run = spawnSync(nexac, ['compile', '--out', path.join(dir, `example-${name}.nxb`), ...sources, 'sdk/nexa/nelvi.nxsh', 'sdk/nexa/nelvi-ui.nxsh', 'sdk/nexa/nelvi-lib.nxsh'], { encoding: 'utf8' });
      assert.equal(run.status, 0, `example ${name}: ${run.stderr}`);
    }
  }

  // Release file
  const release = await import(pathToFileURL(path.resolve('tools/nexa-release.mjs')));
  const good = release.loadRelease();
  assert.ok(release.tagMatches(good.tag, good.version), `tag ${good.tag} does not belong to version ${good.version}`);
  const bad = (mutate) => { const copy = structuredClone(good); mutate(copy); const file = path.join(dir, 'bad.json'); writeFileSync(file, JSON.stringify(copy)); return () => release.loadRelease(file); };
  assert.throws(bad(r => { r.files[0].sha256 = 'abc'; }), /invalid entry/);
  assert.throws(bad(r => { r.files.pop(); }), /missing/);
  assert.throws(bad(r => { r.tag = 'v9.9.9'; }), /disagree/);
  assert.throws(bad(r => { r.tag = `v${r.version}-`; }), /disagree/);
  assert.throws(bad(r => { r.repository = '../x'; }), /repository/);
  release.check();
  console.log('Nexa host layer OK');
} finally { rmSync(dir, { recursive: true, force: true }); }
