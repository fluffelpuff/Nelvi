import type { DiagnosticReader } from './workspace-diagnostics-contract';
export function registerWorkspaceInspector(_windowId: string, _read: DiagnosticReader): () => void { return noop; }
export function workspaceDiagnostic(_kind: 'network'|'events'|'console'|'nexa', _operation: string, _status: string, _windowId = '', _durationMs?: number, _organizationId?: string): void {}
export function beginWorkspaceRequest(_method: string, _windowId = ''): (status: string) => void { return noop; }
function noop(): void {}
