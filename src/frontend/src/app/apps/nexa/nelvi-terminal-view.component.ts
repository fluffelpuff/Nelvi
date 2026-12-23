import { AfterViewInit, Component, ElementRef, EventEmitter, Input, OnDestroy, Output, ViewChild, inject, ChangeDetectionStrategy } from '@angular/core';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import type { Terminal } from '@xterm/xterm';
import type { FitAddon } from '@xterm/addon-fit';
import { resolveXtermConstructor } from '../../shell/terminal/nelvi-xterm-interop';
import { configureXtermScrollbar, ensureXtermStylesheet, xtermStylesApplied } from '../../shell/terminal/nelvi-xterm-styles';
import { waitForTerminalViewport } from '../../shell/terminal/nelvi-terminal-initial-size';

export interface NelviTerminalInputEvent {
  readonly data: string;
  readonly complete: (outputChanged: boolean) => void;
}
export interface NelviTerminalSessionEvent {
  sessionId: string;
  type: 'output'|'action'|'exit'|'error';
  data: unknown;
}
export interface NelviTerminalSessionHost {
  open(cols: number, rows: number): Promise<{sessionId:string;output:string}>;
  write(sessionId:string, data:string): Promise<void>;
  resize(sessionId:string, cols:number, rows:number): Promise<void>;
  restore(sessionId:string): Promise<{sessionId:string;output:string}>;
  close(sessionId:string): Promise<void>;
  listen(callback:(event:NelviTerminalSessionEvent)=>void):()=>void;
  onConnection(callback:(state:string)=>void):()=>void;
  action(sessionId:string, request:{requestId:string;command:string;args:string[]}):Promise<void>;
}
/** Presentation of a terminal. The trusted host of the app window owns WebSocket,
 * window identity and permissions; the program can never obtain a Core transport. */
@Component({
  selector: 'nelvi-terminal-view',
  standalone: true,
  template: '<div #viewport class="terminal-viewport" role="region" aria-label="Terminal output"></div>',
  changeDetection: ChangeDetectionStrategy.Eager,
  styles: [':host { display:block; min-height:220px; width:100%; height:100%; background:#10151e; overflow:hidden; } .terminal-viewport { width:100%; height:100%; min-height:220px; overflow:hidden; }']
})
export class NelviTerminalViewComponent implements AfterViewInit, OnDestroy {
  @ViewChild('viewport', { static:true }) private viewport!: ElementRef<HTMLElement>;
  @Output() readonly inputData = new EventEmitter<NelviTerminalInputEvent>();
  @Input() managed = false;
  @Input() sessionHost?: NelviTerminalSessionHost;
  @Input() scrollback = 4000;
  @Input() inputEnabled = false;
  @Input() lineMode = false;
  @Input() prompt = 'nelvi ~ % ';
  @Input() completions = '';
  private readonly locale = inject(NelviLocaleService);
  private terminal?: Terminal;
  private fit?: FitAddon;
  private resizeObserver?: ResizeObserver;
  private resizeFrame = 0;
  private destroyed = false;
  private sessionID = '';
  private terminalEnded = false;
  private lastSize = '';
  private stopEvents?: ()=>void;
  private stopConnection?: ()=>void;
  private writeQueue: Promise<void> = Promise.resolve();
  private currentOutput = '';
  private appliedOutput = '';
  private inputLine = '';
  private history:string[] = [];
  private historyPosition = 0;

  @Input() set output(value:string) {
    this.currentOutput = String(value ?? '');
    if (!this.managed) this.flushOutput();
  }

  async ngAfterViewInit():Promise<void> {
    let created:Terminal|undefined;
    try {
      const [xtermModule,fitModule] = await Promise.all([
        import('@xterm/xterm'),import('@xterm/addon-fit'),ensureXtermStylesheet()
      ]);
      if (this.destroyed) return;
      const TerminalClass=resolveXtermConstructor<typeof import('@xterm/xterm').Terminal>(xtermModule,'Terminal');
      const FitClass=resolveXtermConstructor<typeof import('@xterm/addon-fit').FitAddon>(fitModule,'FitAddon');
      const terminal=new TerminalClass({
        allowTransparency:false,cursorBlink:true,
        fontFamily:'SFMono-Regular, ui-monospace, Menlo, Monaco, Consolas, monospace',
        fontSize:12.5,lineHeight:1.35,
        scrollback:this.scrollback,convertEol:true,disableStdin:!this.inputEnabled,
        theme:{background:'#10151e',foreground:'#dce3ee',cursor:'#dce3ee',selectionBackground:'#546b96aa'}
      });
      created=terminal;
      const fit=new FitClass();terminal.loadAddon(fit);
      terminal.open(this.viewport.nativeElement);
      configureXtermScrollbar(this.viewport.nativeElement);
      if(!xtermStylesApplied(this.viewport.nativeElement))throw new Error('xterm stylesheet did not apply');
      terminal.attachCustomKeyEventHandler(event=>{
        if((event.metaKey||event.ctrlKey)&&['c','v','a'].includes(event.key.toLowerCase())&&
          event.type==='keydown'&&(event.metaKey||event.shiftKey))return false;
        return true;
      });
      const measurable=await waitForTerminalViewport(
        ()=>{
          const vp=this.viewport.nativeElement;const dims=fit.proposeDimensions();
          return vp.clientWidth>64&&vp.clientHeight>40&&!!dims&&dims.cols>=2&&dims.rows>=2;
        },
        ()=>new Promise<void>(resolve=>requestAnimationFrame(()=>resolve())),
        ()=>this.destroyed
      );
      if(this.destroyed){terminal.dispose();return;}
      if(!measurable)throw new Error('Terminal viewport has no measurable size');
      fit.fit();terminal.reset();terminal.clear();
      this.terminal=terminal;this.fit=fit;
      terminal.onData(data=>{
        if(this.destroyed||!this.inputEnabled)return;
        if(this.managed)this.sendRaw(data);
        else this.handleDelegatedInput(data);
      });
      this.resizeObserver=new ResizeObserver(()=>this.queueFit());
      this.resizeObserver.observe(this.viewport.nativeElement);
      this.queueFit();
      if(this.managed){
        if(!this.inputEnabled||!this.sessionHost){
          terminal.write(this.locale.resolved().toLowerCase().startsWith('de')
            ? 'Terminal nicht verfügbar: Berechtigung nelvi.terminal.execute erforderlich.\r\n'
            : 'Terminal unavailable: permission nelvi.terminal.execute required.\r\n');
          return;
        }
        const host=this.sessionHost;
        this.stopEvents=host.listen(event=>this.handleSessionEvent(event));
        this.stopConnection=host.onConnection(state=>{
          if(state==='connected'&&this.sessionID&&!this.terminalEnded)void this.restoreSession();
        });
        terminal.write('Nelvi Terminal – Bash\r\n');
        const dimensions=terminal;
        try{
          const opened=await host.open(dimensions.cols,dimensions.rows);
          if(this.destroyed){void host.close(opened.sessionId);return;}
          this.sessionID=opened.sessionId;
          if(opened.output)this.writeBase64(opened.output);
        }catch(error){
          if(!this.destroyed)terminal.write(`\r\nTerminal konnte nicht gestartet werden: ${this.errorMessage(error)}\r\n`);
        }
      }else{
        this.flushOutput();
        if(this.lineMode&&this.inputEnabled)terminal.write(this.prompt);
      }
    }catch(error){
      created?.dispose();this.terminal=undefined;this.fit=undefined;
      if(!this.destroyed)this.viewport.nativeElement.textContent=`Terminaldarstellung konnte nicht geladen werden: ${this.errorMessage(error)}`;
    }
  }

  private errorMessage(error:unknown):string {
    return error instanceof Error?error.message:String(error);
  }
  private writeBase64(data:string):void {
    if(!this.terminal||this.destroyed)return;
    try{
      const binary=atob(data);
      const bytes=new Uint8Array(binary.length);
      for(let i=0;i<binary.length;i++)bytes[i]=binary.charCodeAt(i);
      this.terminal.write(bytes);
    }catch{this.terminal.write('\r\n[Ungültige Terminalausgabe]\r\n');}
  }
  private handleSessionEvent(event:NelviTerminalSessionEvent):void {
    if(!this.sessionID||event.sessionId!==this.sessionID||this.destroyed)return;
    if(event.type==='output'&&typeof event.data==='string')this.writeBase64(event.data);
    else if(event.type==='exit'){
      this.terminalEnded=true;
      this.terminal?.write(`\r\n[Terminal beendet: ${String(event.data)}]\r\n`);
    }else if(event.type==='error')this.terminal?.write(`\r\n[Terminalfehler: ${String(event.data)}]\r\n`);
    else if(event.type==='action'&&event.data&&typeof event.data==='object'){
      const request=event.data as {requestId:string;command:string;args:string[]};
      if(request.requestId&&this.sessionHost)void this.sessionHost.action(this.sessionID,request);
    }
  }
  private async restoreSession():Promise<void>{
    const session=this.sessionID;const host=this.sessionHost;
    if(!session||!host||this.destroyed)return;
    try{
      const restored=await host.restore(session);
      if(this.destroyed||this.sessionID!==session)return;
      this.terminal?.reset();this.terminal?.clear();
      this.writeBase64(restored.output);
    }catch{ /* The Core controls expired/disconnected session cleanup. */ }
  }
  private sendRaw(data:string):void{
    const host=this.sessionHost,session=this.sessionID;
    if(!host||!session||this.terminalEnded)return;
    const raw=new TextEncoder().encode(data);
    if(raw.length>8192)return;
    const base64=btoa(Array.from(raw,byte=>String.fromCharCode(byte)).join(''));
    this.writeQueue=this.writeQueue.then(()=>host.write(session,base64)).catch(error=>{
      if(!this.destroyed)this.terminal?.write(`\r\n[Verbindung: ${this.errorMessage(error)}]\r\n`);
    });
  }
  private flushOutput():void{
    if(!this.terminal||this.destroyed||this.currentOutput===this.appliedOutput)return;
    if(this.currentOutput.startsWith(this.appliedOutput))this.terminal.write(this.currentOutput.slice(this.appliedOutput.length));
    else{this.terminal.reset();this.terminal.clear();this.terminal.write(this.currentOutput);}
    this.appliedOutput=this.currentOutput;
  }
  private redrawLine():void{
    if(!this.terminal)return;
    this.terminal.write('\r\x1b[2K'+this.prompt+this.inputLine);
  }
  private handleDelegatedInput(data:string):void{
    if(!this.lineMode){this.inputData.emit({data,complete:()=>undefined});return;}
    if(!this.terminal)return;
    if(data==='\r'){
      const entered=this.inputLine;
      this.inputLine='';
      if(entered&&this.history.at(-1)!==entered){this.history.push(entered);if(this.history.length>200)this.history.shift();}
      this.historyPosition=this.history.length;
      this.terminal.write('\r\n');
      this.inputData.emit({data:entered,complete:()=>{if(!this.destroyed)this.terminal?.write(this.prompt);}});
      return;
    }
    if(data==='\x7f'){this.inputLine=this.inputLine.slice(0,-1);this.redrawLine();return;}
    if(data==='\x03'){this.inputLine='';this.terminal.write('^C\r\n'+this.prompt);return;}
    if(data==='\x1b[A'||data==='\x1b[B'){
      this.historyPosition=Math.max(0,Math.min(this.history.length,this.historyPosition+(data==='\x1b[A'?-1:1)));
      this.inputLine=this.history[this.historyPosition]||'';this.redrawLine();return;
    }
    if(data==='\t'){
      const options=this.completions.split(',').map(s=>s.trim()).filter(s=>s.startsWith(this.inputLine));
      if(options.length===1){this.inputLine=options[0];this.redrawLine();}
      return;
    }
    const printable=data.replace(/[\x00-\x1f\x7f\x1b]/g,'');
    this.inputLine=(this.inputLine+printable).slice(0,4096);this.redrawLine();
  }
  private queueFit():void {
    cancelAnimationFrame(this.resizeFrame);
    this.resizeFrame=requestAnimationFrame(()=>{
      if(this.destroyed||this.viewport.nativeElement.clientWidth<=0||this.viewport.nativeElement.clientHeight<=0)return;
      this.fit?.fit();
      const terminal=this.terminal,host=this.sessionHost;
      if(!terminal||!this.managed||!host||!this.sessionID)return;
      const current=`${terminal.cols}x${terminal.rows}`;
      if(current===this.lastSize)return;
      this.lastSize=current;
      void host.resize(this.sessionID,terminal.cols,terminal.rows).catch(()=>undefined);
    });
  }
  ngOnDestroy():void {
    this.destroyed=true;
    this.stopEvents?.();this.stopConnection?.();
    cancelAnimationFrame(this.resizeFrame);this.resizeObserver?.disconnect();
    if(this.sessionID&&this.sessionHost)void this.sessionHost.close(this.sessionID).catch(()=>undefined);
    this.terminal?.dispose();
  }
}
