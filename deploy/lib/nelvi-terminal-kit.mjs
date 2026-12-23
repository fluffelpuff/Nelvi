/** The one host TUI rendering/input adapter. All deployment operations remain in
 * their existing modules; this module never invokes Docker or changes state.
 * Terminal-Kit owns the alternate screen, key decoding and diff ScreenBuffer.
 */
import {createRequire} from 'node:module';
const require=createRequire(import.meta.url);

export function terminalKit(){
  try{return require('terminal-kit');}
  catch(error){
    if(error?.code==='MODULE_NOT_FOUND')throw new Error(
      'Terminal-Kit is not installed. Install the pinned deploy dependency first: npm install --prefix deploy --omit=dev --no-audit --no-fund');
    throw error;
  }
}
const strip=v=>String(v??'').replace(/\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07]*(?:\x07|\x1b\\))/g,'')
  .replace(/[\x00-\x1f\x7f-\x9f]/g,' ');
const graphemes=s=>[...new Intl.Segmenter(undefined,{granularity:'grapheme'}).segment(strip(s))].map(x=>x.segment);
function glyphWidth(g){
  if(!g||/^\p{Mark}+$/u.test(g))return 0;
  if(/\p{Extended_Pictographic}/u.test(g)||/\p{Regional_Indicator}/u.test(g))return 2;
  const code=g.codePointAt(0);
  return code>=0x1100&&(code<=0x115f||code>=0x2329&&code<=0x232a||
    code>=0x2e80&&code<=0xa4cf||code>=0xac00&&code<=0xd7a3||
    code>=0xf900&&code<=0xfaff||code>=0xfe10&&code<=0xfe19||
    code>=0xfe30&&code<=0xfe6f||code>=0xff00&&code<=0xff60||
    code>=0xffe0&&code<=0xffe6)?2:1;
}
export function textWidth(s){return graphemes(s).reduce((n,g)=>n+glyphWidth(g),0);}
export function fitText(s,columns){
  if(columns<=0)return '';
  let result='',used=0;
  for(const glyph of graphemes(s)){
    const w=glyphWidth(glyph);
    if(used+w>columns){
      const tail='…';const cut=columns-1;
      while(textWidth(result)>cut)result=graphemes(result).slice(0,-1).join('');
      return result+tail;
    }
    result+=glyph;used+=w;
  }
  return result+' '.repeat(Math.max(0,columns-used));
}
export function dialogGeometry(columns,rows,lineCount){
  const screenWidth=Math.max(1,Math.floor(columns||80));
  const screenHeight=Math.max(1,Math.floor(rows||24));
  const width=Math.min(92,Math.max(1,screenWidth-2));
  const maxContent=Math.max(0,screenHeight-6);
  const content=Math.min(lineCount,maxContent);
  const height=content+4;
  return {x:Math.floor((screenWidth-width)/2),y:Math.floor((screenHeight-height)/2),
    width,height,content,screenWidth,screenHeight};
}
export function keyInfo(name){
  const lookup={UP:'up',DOWN:'down',LEFT:'left',RIGHT:'right',PAGE_UP:'pageup',PAGE_DOWN:'pagedown',
    HOME:'home',END:'end',F1:'f1',ESCAPE:'escape',ENTER:'return',KP_ENTER:'return',TAB:'tab',SHIFT_TAB:'backtab',
    BACKSPACE:'backspace',DELETE:'delete',SPACE:'space'};
  if(name==='CTRL_C')return {char:'',key:{name:'c',ctrl:true}};
  if(name?.startsWith('CTRL_'))return {char:'',key:{name:name.slice(5).toLowerCase(),ctrl:true}};
  if(name?.startsWith('ALT_'))return {char:'',key:{name:name.slice(4).toLowerCase(),meta:true}};
  if(lookup[name])return {char:name==='SPACE'?' ':'',key:{name:lookup[name]}};
  return typeof name==='string'&&textWidth(name)<=2&&!/[\x00-\x1f\x7f]/.test(name)?
    {char:name,key:{name:name.toLowerCase()}}:{char:'',key:{name:'unknown'}};
}
const palette={
  body:{color:0,bgColor:7},selected:{color:15,bgColor:4,bold:true},
  status:{color:4,bgColor:7,bold:true},muted:{color:8,bgColor:7},
  warning:{color:3,bgColor:7,bold:true},bad:{color:1,bgColor:7,bold:true},
  good:{color:2,bgColor:7,bold:true},bar:{color:4,bgColor:7,bold:true},
  heading:{color:15,bgColor:4,bold:true},footer:{color:15,bgColor:4},
  border:{color:15,bgColor:4},outer:{color:7,bgColor:0}
};
// A separate high-contrast menuconfig theme for host update progress.
// Status is conveyed by text/symbols too; completion never relies on green.
const menuconfigPalette={
  body:{color:0,bgColor:7}, selected:{color:15,bgColor:4,bold:true},
  status:{color:4,bgColor:7,bold:true},muted:{color:0,bgColor:7},
  warning:{color:0,bgColor:7,bold:true},bad:{color:1,bgColor:7,bold:true},
  good:{color:0,bgColor:7,bold:true},bar:{color:4,bgColor:7,bold:true},
  heading:{color:15,bgColor:4,bold:true},footer:{color:15,bgColor:4},
  border:{color:15,bgColor:4},outer:{color:7,bgColor:4}
};
/** Production uses terminal-kit. `kit` may be supplied by tests only. */
export function createTuiSession({input=process.stdin,output=process.stdout,kit=terminalKit(),onKey=()=>{},onResize=()=>{},enableInput=true}={}){
  if(!input?.isTTY||!output?.isTTY)throw Error('An interactive terminal is required');
  const term=input===process.stdin&&output===process.stdout?kit.terminal:
    kit.createTerminal({stdin:input,stdout:output,stderr:process.stderr,appId:'nelvi',appName:'Nelvi'});
  if(!term||typeof kit.ScreenBuffer!=='function')throw Error('Terminal-Kit ScreenBuffer is unavailable');
  let closed=false,buffer=null,geometryKey='',lastDraw=null;
  const resize=()=>{if(closed)return;buffer=null;geometryKey='';if(lastDraw)render(...lastDraw);onResize();};
  const inputHandler=name=>{if(closed)return;const {char,key}=keyInfo(name);onKey(char,key);};
  term.fullscreen(true);
  if(enableInput){term.grabInput();term.on('key',inputHandler);}
  if(typeof term.hideCursor==='function')term.hideCursor(true);
  output.on('resize',resize);
  // Generic terminals report a resize through their output stream, too.
  function render(rows=[],{title='Nelvi',footer='',theme='default'}={}){
    if(closed)return null;
    lastDraw=[rows,{title,footer,theme}];
    const colors=theme==='menuconfig'?menuconfigPalette:palette;
    const cols=Math.max(1,output.columns||term.width||80),lines=Math.max(1,output.rows||term.height||24);
    const key=`${cols}x${lines}`;
    if(!buffer||geometryKey!==key){
      geometryKey=key;
      buffer=new kit.ScreenBuffer({dst:term,width:cols,height:lines});
      term.clear();
    }
    buffer.fill({char:' ',attr:colors.outer});
    const g=dialogGeometry(cols,lines,rows.length);
    const put=(x,y,text,attr)=>{
      if(y<0||y>=lines||x>=cols)return;
      buffer.put({x:Math.max(0,x),y,attr:process.env.NO_COLOR?{color:7,bgColor:0}:attr},
        fitText(text,Math.min(cols-x,textWidth(text))));
    };
    if(g.width>=12&&g.height>=4){
      const line=(kind,text,y)=>put(g.x,y,'║'+fitText(text,g.width-2)+'║',colors[kind]);
      put(g.x,g.y,'╔'+'═'.repeat(g.width-2)+'╗',colors.border);
      line('heading',fitText(` ${title} `,g.width-2),g.y+1);
      for(let i=0;i<g.content;i++){
        const entry=typeof rows[i]==='string'?{text:rows[i],kind:'body'}:rows[i]||{};
        // A consistent blank edge avoids text touching the frame border.
        const inner=' '+fitText(entry.text??'',Math.max(0,g.width-4))+' ';
        line(colors[entry.kind]?entry.kind:'body',inner,g.y+2+i);
      }
      line('footer',fitText(` ${footer} `,g.width-2),g.y+2+g.content);
      put(g.x,g.y+3+g.content,'╚'+'═'.repeat(g.width-2)+'╝',colors.border);
    }
    buffer.draw({delta:true});
    return {top:g.y,left:g.x,width:g.width,height:g.height,visibleRowCount:g.content};
  }
  function close(){
    if(closed)return;closed=true;
    output.off('resize',resize);
    if(enableInput){term.off('key',inputHandler);term.grabInput(false);}
    if(typeof term.hideCursor==='function')term.hideCursor(false);
    term.fullscreen(false);term.styleReset();
    if(typeof input.pause==='function')input.pause();
  }
  return {render,close,term};
}

/** One Terminal-Kit fullscreen session shared by menus, wizard steps and results.
 * Child views exchange only the key handler. Suspend for native scripts which
 * require exclusive ownership of stdin/stdout; resume before rendering again.
 */
export function createTuiHost({input=process.stdin,output=process.stdout,kit=terminalKit()}={}){
  let session=null,listener=null;
  const open=()=>{if(!session)session=createTuiSession({input,output,kit,
    onKey:(character,key)=>listener?.(character,key)});};
  return {
    view({onKey=()=>{}}={}){
      open();listener=onKey;
      let detached=false;
      return {
        render:(...args)=>{if(!detached)session?.render(...args);},
        close:()=>{if(!detached){detached=true;if(listener===onKey)listener=null;}}
      };
    },
    suspend(){listener=null;session?.close();session=null;},
    resume(){open();},
    close(){this.suspend();},
    get isOpen(){return session!==null;}
  };
}
