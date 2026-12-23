import { NelviUiCommandPresentation } from '../commands/nelvi-command.models';

export type NelviRibbonMode='compact'|'standard'|'tabbed';

export interface NelviRibbonCommandRef {
  command:string;
  presentation?:NelviUiCommandPresentation;
  priority?:number;
}

export interface NelviRibbonGroup {
  id:string;
  label:string;
  priority:number;
  contextual?:boolean;
  commands:NelviRibbonCommandRef[];
}

export interface NelviRibbonTab {
  id:string;
  label:string;
  contextual?:boolean;
  groups:NelviRibbonGroup[];
}

export interface NelviRibbonDefinition {
  mode:NelviRibbonMode;
  groups:NelviRibbonGroup[];
  tabs:NelviRibbonTab[];
}

export interface NelviWindowStatus {
  text:string;
  tone:'default'|'info'|'success'|'warning'|'danger';
}
export interface NelviWindowChrome {
  mode:'standard'|'sidebar'|'frame'|'unified'|'seamless';
  sidebarWidth?:string;
  /** True only when the window actually contains a visible navigation/sidebar pane. */
  hasSidebar?:boolean;
}
