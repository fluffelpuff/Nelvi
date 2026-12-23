/**
 * Window shell functions of the Nexa VM (`nelvi::SetWindowTitle`, `nelvi::Notify`, ...).
 * They have no Core API method: they ask the shell that owns the window. The table
 * of names and types is `NELVI_NEXA_BRIDGES`, generated together with `nelvi.nxsh`.
 */
import type { HostHandler, Value } from '@nexa/web';
import { NELVI_NEXA_BRIDGES } from './nelvi-nexa-api.generated';
import { resolveType } from './nelvi-nexa-host';
import { fromJson } from './nelvi-nexa-values';

export type NelviNexaTone = 'info' | 'success' | 'warning' | 'error';
const TONES: ReadonlySet<string> = new Set(['info', 'success', 'warning', 'error']);
/** Parameters travel as JSON text; this bounds what a program may hand to the shell. */
export const NELVI_NEXA_MAX_PARAMETER_BYTES = 64 * 1024;

/** A command of the window: palette, context menu and shortcut. Running it delivers `nelvi::CommandInvoked(id)` to the program. */
export interface NelviNexaCommand {
  id: string;
  label: string;
  description: string;
  icon: string;
  category: string;
  shortcut: string;
  contextMenu: boolean;
  /** Which items the context menu entry belongs to (`background` for none); without it, to all. */
  contextKind?: string[];
  /** False keeps the command out of the command palette. */
  palette?: boolean;
  /** `action` (default) or `toggle`. */
  kind?: 'action' | 'toggle';
  keywords?: string[];
  visible?: boolean;
  enabled?: boolean;
  checked?: boolean;
  busy?: boolean;
}

/** The event a program subscribes to for its commands. */
export const NELVI_NEXA_COMMAND_EVENT = 'nelvi::CommandInvoked';

export type NelviNexaChromeMode = 'standard' | 'frame' | 'unified' | 'seamless';
export type NelviNexaStatusTone = 'default' | 'info' | 'success' | 'warning' | 'danger';
const STATUS_TONES: ReadonlySet<string> = new Set(['default', 'info', 'success', 'warning', 'danger']);
const CHROME_MODES: ReadonlySet<string> = new Set(['standard', 'frame', 'unified', 'seamless']);

export type NelviNexaUploadScope = 'user' | 'bundle' | 'temp' | 'shared' | 'external';
const UPLOAD_SCOPES: ReadonlySet<string> = new Set(['user', 'bundle', 'temp', 'shared', 'external']);

export interface NelviNexaShell {
  /** Lets the user choose a file (from the computer or from Nelvi), uploads it and returns its id and name, or null after Cancel. */
  uploadFile(accept: readonly string[], scope: NelviNexaUploadScope, path: string, uniquePath: boolean, sourceId: string): Promise<{ id: string; name: string } | null>;
  /** Opens the Shell's file dialog. The result is the list of chosen files, or null when the user cancelled. */
  pickFiles(options: Record<string, unknown>): Promise<unknown>;
  /** Opens a file with the app registered for it; returns the id of the new window, if any. */
  openFile(file: Record<string, unknown>, parameters: Record<string, unknown>): string | undefined;
  /** The look of the window frame. `standard` is the plain frame; the others let a sidebar reach into the title bar. */
  /** Changes how a registered command looks: shown, usable, ticked, busy. */
  patchCommand(id: string, patch: Partial<NelviNexaCommand>): void;
  setChrome(mode: NelviNexaChromeMode, sidebarWidth: string, hasSidebar: boolean): void;
  /** The status line of the window. An empty text removes it. */
  setStatus(text: string, tone: NelviNexaStatusTone): void;
  /** Whether the window holds changes that are not saved; closing it then asks the user first. */
  setUnsaved(unsaved: boolean): void;
  /** Adds or replaces the command with this id; the shell shows it in the palette, menus and shortcuts. */
  setCommand(command: NelviNexaCommand): void;
  openWindow(windowType: string, parameters: Record<string, unknown>): string | undefined;
  openSystemSurface(serviceId: string, surfaceId: string, serviceInstanceId: string): string | undefined;
  setWindowTitle(title: string): void;
  closeWindow(): boolean | Promise<boolean>;
  notify(message: string, tone?: NelviNexaTone): void;
  translate(key: string, parameters?: Record<string, unknown>): string;
  locale(): string;
  /** Date and time of an ISO timestamp in the user's language. */
  formatDateTime(value: string): string;
  formatNumber(value: number, maximumFractionDigits: number): string;
  formatBytes(value: number): string;
  /** Shows an appearance choice before it is saved. */
  previewAppearance(field: NelviNexaAppearanceField, value: string): void;
  /** Makes a saved settings answer of the Core the appearance and language of the Shell. */
  applySettings(settings: unknown): Promise<void>;
  /** What the window was opened with, for example the file of a file association. */
  launchParameters(): Readonly<Record<string, unknown>>;
}

/** Parses the JSON text of a parameter object. Anything but an object, or a text over the limit, is refused. */
export type NelviNexaAppearanceField = 'accentColor' | 'backgroundColor' | 'wallpaperId' | 'glassClarity' | 'glassContrast';
const APPEARANCE_FIELDS: ReadonlySet<string> = new Set(['accentColor', 'backgroundColor', 'wallpaperId', 'glassClarity', 'glassContrast']);

export function parseParameters(text: string): Record<string, unknown> {
  if (text === '') return {};
  if (new TextEncoder().encode(text).byteLength > NELVI_NEXA_MAX_PARAMETER_BYTES) throw new Error('Nexa parameters are too large');
  const value: unknown = JSON.parse(text);
  if (value === null || typeof value !== 'object' || Array.isArray(value)) throw new Error('Nexa parameters must be a JSON object');
  return value as Record<string, unknown>;
}

const text = (value: string): Value => ({ type: 'string', value });
const argText = (request: { readonly args: readonly Value[] }, index: number): string => {
  const value = request.args[index]?.value;
  return typeof value === 'string' ? value : '';
};

/** A file as the Shell hands it over (launch parameters, file dialog), with the usual field names; null without an id. */
function sharedFile(value: unknown): Record<string, unknown> | null {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) return null;
  const file = value as Record<string, unknown>;
  const id = file['id'] || file['fileId'] || file['itemId'];
  if (!id) return null;
  return { ...file, id, name: file['name'] || file['fileName'] || '', mime: file['mime'] || file['contentType'] || '' };
}

/** A program's `FileView`; without a file every field is empty, so `id == ""` means none. */
const fileValue = (file: Record<string, unknown> | null): Value => {
  const view = resolveType('FileView');
  return { type: view.text, value: fromJson(view.type, file) };
};

export function nelviNexaBridgeFunctions(shell: () => NelviNexaShell): Record<string, HostHandler> {
  const handlers: Record<string, HostHandler> = {
    'nelvi::Notify': request => {
      const tone = argText(request, 1);
      shell().notify(argText(request, 0), TONES.has(tone) ? tone as NelviNexaTone : 'info');
      return undefined;
    },
    'nelvi::SetWindowTitle': request => { shell().setWindowTitle(argText(request, 0)); return undefined; },
    'nelvi::OpenWindow': request => text(shell().openWindow(argText(request, 0), parseParameters(argText(request, 1))) ?? ''),
    'nelvi::OpenSystemSurface': request => text(shell().openSystemSurface(argText(request, 0), argText(request, 1), argText(request, 2)) ?? ''),
    'nelvi::CloseWindow': async () => ({ type: 'bool', value: await shell().closeWindow() === true }),
    'nelvi::Translate': request => text(shell().translate(argText(request, 0), parseParameters(argText(request, 1)))),
    'nelvi::Locale': () => text(shell().locale()),
    'nelvi::FormatDateTime': request => text(shell().formatDateTime(argText(request, 0))),
    'nelvi::FormatNumber': request => text(shell().formatNumber(Number(request.args[0]?.value), Math.min(6, Math.max(0, Number(request.args[1]?.value) || 0)))),
    'nelvi::FormatBytes': request => text(shell().formatBytes(Number(request.args[0]?.value))),
    'nelvi::PreviewAppearance': request => {
      const field = argText(request, 0);
      if (!APPEARANCE_FIELDS.has(field)) throw new Error(`Invalid appearance field ${field}`);
      shell().previewAppearance(field as NelviNexaAppearanceField, argText(request, 1));
      return undefined;
    },
    'nelvi::LaunchParameter': request => {
      const value = shell().launchParameters()[argText(request, 0)];
      return text(typeof value === 'string' ? value : '');
    },
    'nelvi::LaunchFile': () => fileValue(sharedFile(shell().launchParameters()['file'])),
    'nelvi::PickFile': async request => {
      const accept = argText(request, 0).split(',').map(value => value.trim()).filter(Boolean);
      const picked = await shell().pickFiles({ kind: 'file', multiple: false, title: argText(request, 1), accept });
      return fileValue(Array.isArray(picked) ? sharedFile(picked[0]) : null);
    },
    // Options and files travel as JSON text (see parseParameters); the answer is a JSON array, or an empty text after Cancel.
    'nelvi::PickFiles': async request => {
      const picked = await shell().pickFiles(parseParameters(argText(request, 0)));
      return text(picked === null || picked === undefined ? '' : JSON.stringify(picked));
    },
    'nelvi::OpenFile': request => text(shell().openFile(parseParameters(argText(request, 0)), parseParameters(argText(request, 1))) ?? ''),
    // The answer is `id`, a line break and the file name; an empty text after Cancel.
    'nelvi::UploadFile': async request => {
      const scope = argText(request, 1);
      if (!UPLOAD_SCOPES.has(scope)) throw new Error(`Invalid upload scope ${scope}`);
      const accept = argText(request, 0).split(',').map(value => value.trim()).filter(Boolean);
      const sourceId = argText(request, 4);
      if (scope === 'external' && !sourceId) throw new Error('Storage source is missing.');
      const uploaded = await shell().uploadFile(accept, scope as NelviNexaUploadScope, argText(request, 2), request.args[3]?.value === true, sourceId);
      return text(uploaded ? `${uploaded.id}\n${uploaded.name}` : '');
    },
    'nelvi::SetChrome': request => {
      const mode = argText(request, 0);
      if (!CHROME_MODES.has(mode)) throw new Error(`Invalid window chrome ${mode}`);
      shell().setChrome(mode as NelviNexaChromeMode, argText(request, 1), request.args[2]?.value === true);
      return undefined;
    },
    'nelvi::SetStatus': request => {
      const tone = argText(request, 1);
      shell().setStatus(argText(request, 0), STATUS_TONES.has(tone) ? tone as NelviNexaStatusTone : 'default');
      return undefined;
    },
    'nelvi::SetUnsaved': request => { shell().setUnsaved(request.args[0]?.value === true); return undefined; },
    'nelvi::SetCommandState': request => {
      shell().patchCommand(argText(request, 0), { visible: request.args[1]?.value === true, enabled: request.args[2]?.value === true, checked: request.args[3]?.value === true, busy: request.args[4]?.value === true });
      return undefined;
    },
    'nelvi::SetCommandKind': request => {
      const kind = argText(request, 1);
      if (kind !== 'action' && kind !== 'toggle') throw new Error(`Invalid command kind ${kind}`);
      shell().patchCommand(argText(request, 0), { kind, keywords: argText(request, 2).split('\n').map(word => word.trim()).filter(Boolean).slice(0, 16) });
      return undefined;
    },
    'nelvi::SetCommandContext': request => {
      const contextKind = argText(request, 1).split(',').map(kind => kind.trim()).filter(Boolean).slice(0, 8);
      shell().patchCommand(argText(request, 0), { contextKind, palette: request.args[2]?.value === true });
      return undefined;
    },
    'nelvi::SetCommand': request => {
      const id = argText(request, 0);
      if (!/^[a-z][a-z0-9._-]{0,127}$/.test(id)) throw new Error(`Invalid command id ${id}`);
      shell().setCommand({
        id, label: argText(request, 1), description: argText(request, 2), icon: argText(request, 3),
        category: argText(request, 4), shortcut: argText(request, 5), contextMenu: request.args[6]?.value === true,
      });
      return undefined;
    },
  };
  for (const name of Object.keys(NELVI_NEXA_BRIDGES)) if (!handlers[name]) throw new Error(`Nexa bridge ${name} has no implementation`);
  for (const name of Object.keys(handlers)) if (!NELVI_NEXA_BRIDGES[name]) throw new Error(`Nexa bridge ${name} is not declared`);
  return handlers;
}
