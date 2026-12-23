export type NelviUiCommandKind='action'|'toggle'|'dropdown'|'split'|'select';
export type NelviUiCommandPresentation='compact'|'normal'|'large';
export type NelviCommandSurface='button'|'ribbon'|'shortcut'|'palette'|'context-menu'|'api';

export interface NelviCommandFocus {
  tag:string;
  role?:string;
  id?:string;
  name?:string;
  type?:string;
}

/** Runtime context supplied to every command state evaluation and execution. */
export interface NelviCommandContext {
  userId?:string;
  organizationId?:string;
  bundleId?:string;
  appId?:string;
  appInstanceId?:string;
  windowId?:string;
  windowType?:string;
  parameters?:Readonly<Record<string,unknown>>;
  selection?:unknown;
  focus?:NelviCommandFocus;
  surface?:NelviCommandSurface;
}

export interface NelviUiCommandState {
  visible:boolean;
  enabled:boolean;
  checked:boolean;
  busy:boolean;
  value?:unknown;
}

export interface NelviUiCommandOption {
  id:string;
  label:string;
  value?:unknown;
  icon?:string;
}

export interface NelviUiCommandDefinition {
  id:string;
  label:string;
  description?:string;
  icon?:string;
  category?:string;
  keywords?:string[];
  shortcut?:string;
  kind?:NelviUiCommandKind;
  options?:NelviUiCommandOption[];
  /** Palette participation defaults to true. */
  palette?:boolean;
  /** Context-menu participation defaults to false. */
  contextMenu?:boolean;
  /** Optional object kind filter for the existing Shell context menu. */
  contextKind?:readonly string[];
  /** Allows a shortcut while an editable control owns focus. Defaults to false. */
  allowInInput?:boolean;
}

export interface NelviUiCommandRegistration extends NelviUiCommandDefinition {
  execute:(context:NelviCommandContext,option?:NelviUiCommandOption)=>void|Promise<void>;
  state?:(context:NelviCommandContext)=>Partial<NelviUiCommandState>;
}

export interface NelviUiCommandView extends NelviUiCommandDefinition,NelviUiCommandState {
  scope:'window'|'instance'|'global';
  context:NelviCommandContext;
}
