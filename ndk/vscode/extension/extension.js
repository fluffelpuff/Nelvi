'use strict';
// No npm dependencies: packaged VS Code API is injected by the extension host.
const vscode = require('vscode');
const fs = require('node:fs');
const path = require('node:path');

async function projectDir() {
  const editor = vscode.window.activeTextEditor;
  const fromEditor = editor && vscode.workspace.getWorkspaceFolder(editor.document.uri);
  const folders = vscode.workspace.workspaceFolders || [];
  const candidates = fromEditor ? [fromEditor, ...folders.filter(x=>x!==fromEditor)] : folders;
  for (const folder of candidates) {
    const root = folder.uri.fsPath;
    const app = fs.existsSync(path.join(root, 'app.json'));
    const service = fs.existsSync(path.join(root, 'service.json'));
    if (app && service) {
      vscode.window.showErrorMessage('Nelvi NDK: Project folder contains both app.json and service.json. Open a single component project.');
      return null;
    }
    if (app || service) return { path: root, type: service ? 'service' : 'app' };
  }
  vscode.window.showErrorMessage('Nelvi NDK: Open a project folder containing app.json or service.json first.');
  return null;
}

async function runNDK(command) {
  if (!vscode.workspace.isTrusted) {
    vscode.window.showErrorMessage('Nelvi NDK commands require a trusted workspace.');
    return;
  }
  const project = await projectDir();
  if (!project) return;
  if (project.type === 'service' && command === 'preview') {
    vscode.window.showErrorMessage('Nelvi NDK: Backend services do not have a UI browser preview. Use Build or Validate.');
    return;
  }
  if (project.type === 'service' && command === 'compatibility') {
    vscode.window.showErrorMessage('Nelvi NDK: App compatibility analysis applies only to app projects.');
    return;
  }
  const cwd = project.path;
  const cfg = vscode.workspace.getConfiguration('nelvi.ndk');
  const executable = cfg.get('executable', 'ndk');
  const port = cfg.get('previewPort', 4173);
  const manifestFile = project.type === 'service' ? 'service.json' : 'app.json';
  let manifest = {};
  try { manifest = JSON.parse(fs.readFileSync(path.join(cwd, manifestFile), 'utf8')); }
  catch (error) { vscode.window.showErrorMessage(`Nelvi NDK: Could not read ${manifestFile}: ${error.message}`); return; }
  const extension = project.type === 'service' ? '.nservice' : '.napp';
  const artifact = path.join('dist', String(manifest.id || 'invalid') + extension);
  const args = command === 'preview' ? ['dev','--preview','--port',String(port)]
    : command === 'validate' ? ['validate','.']
    : command === 'verify' ? ['verify',artifact]
    : command === 'dependencies' ? ['dependencies','--source','.','--artifacts','service-artifacts']
    : command === 'compatibility' ? ['compatibility','--source','.']
    : command === 'doctor' ? ['doctor','--source','.'] : ['build'];
  const name = `Nelvi NDK: ${command}`;
  const task = new vscode.Task({type: 'nelvi-ndk', task: command}, vscode.TaskScope.Workspace, name,
    'Nelvi', new vscode.ProcessExecution(executable, args, {cwd}), []);
  task.presentationOptions = {reveal: vscode.TaskRevealKind.Always, panel: vscode.TaskPanelKind.Dedicated};
  await vscode.tasks.executeTask(task);
}

function activate(context) {
  for (const cmd of ['build','validate','verify','dependencies','compatibility','doctor','preview']) {
    context.subscriptions.push(vscode.commands.registerCommand(`nelvi.ndk.${cmd}`, ()=>runNDK(cmd)));
  }
  context.subscriptions.push(vscode.commands.registerCommand('nelvi.ndk.openPreview', () => {
    const port = vscode.workspace.getConfiguration('nelvi.ndk').get('previewPort', 4173);
    if (!Number.isInteger(port) || port < 1024 || port > 65535) {
      vscode.window.showErrorMessage('Invalid Nelvi NDK preview port.'); return;
    }
    return vscode.env.openExternal(vscode.Uri.parse(`http://127.0.0.1:${port}/`));
  }));
}

function deactivate() {}
module.exports = {activate, deactivate};
