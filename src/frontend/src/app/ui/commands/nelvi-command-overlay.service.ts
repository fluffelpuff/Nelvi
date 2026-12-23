import { Injectable, signal } from '@angular/core';

export interface NelviContextMenuState { windowId?:string; x:number; y:number; }

@Injectable({providedIn:'root'})
export class NelviCommandOverlayService {
  readonly paletteOpen=signal(false);
  readonly paletteWindowId=signal<string|undefined>(undefined);
  readonly query=signal('');
  readonly contextMenu=signal<NelviContextMenuState|null>(null);

  openPalette(windowId?:string,query=''):void {
    this.contextMenu.set(null); this.paletteWindowId.set(windowId); this.query.set(query); this.paletteOpen.set(true);
  }
  closePalette():void{this.paletteOpen.set(false);this.query.set('');}
  openContextMenu(windowId:string|undefined,x:number,y:number):void{
    this.closePalette(); this.contextMenu.set({windowId,x,y});
  }
  closeContextMenu():void{this.contextMenu.set(null);}
  closeAll():void{this.closePalette();this.closeContextMenu();}

  handleGlobalShortcut(event:KeyboardEvent,activeWindowId?:string):boolean {
    const key=event.key;
    if(typeof key!=='string'||key.length===0)return false;
    const primary=event.ctrlKey||event.metaKey;
    const normalizedKey=key.toLowerCase();
    const palette=primary&&!event.altKey&&((!event.shiftKey&&normalizedKey==='k')||(event.shiftKey&&normalizedKey==='p'));
    if(!palette)return false;
    event.preventDefault();event.stopPropagation();
    this.paletteOpen()?this.closePalette():this.openPalette(activeWindowId);
    return true;
  }
}
