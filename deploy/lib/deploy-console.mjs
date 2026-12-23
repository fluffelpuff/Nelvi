#!/usr/bin/env node
/**
 * Desktop build presentation. The Go host manager is the sole
 * authority for installation, maintenance and deployment.
 * No external package, alternate installer, or Docker data mutation here.
 */
import {spawn} from 'node:child_process';
import {createTuiSession} from './nelvi-terminal-kit.mjs';

const args=process.argv.slice(2);
const command=args.shift();
const action=(args.find(arg=>arg.startsWith('--action='))||'--action=build').slice(9);
const value=name=>{
  const flag=args.find(arg=>arg.startsWith(`--${name}=`));
  return flag?flag.slice(name.length+3):'';
};
const language=value('lang')==='de'?'de':'en';
const version=value('version')||'—';
const mode=value('mode')||'workspace';
const engine=value('engine')||'host';
const profile=value('profile')||'local';
const step=value('step')||'';
const de=language==='de';
const labels=de?{
  title:'Nelvi · Updatekonfiguration', version:'Zielversion',engine:'Container-Engine',mode:'Betriebsmodus',profile:'Updateweg',
  host:'Docker Compose (Host)',dind:'Docker-in-Docker','install-dind':'Docker-in-Docker',command:'Docker',gateway:'Fedora-Gateway',
  local:'Lokal / Entwicklung',production:'Produktiv / Wartungsfreigabe',
  workspace:'Workspace',compose:'Workspace + Compose',
  start:'Update starten',details:'Sicherheitsinformationen',cancel:'Abbrechen',
  help:'↑/↓ Auswahl   Enter Bestätigen   Esc Abbrechen',
  warning:'Achtung: Aktive Sitzungen können unterbrochen werden.',
  explanation:'Es werden ausschließlich vorhandene Container und Volumes aktualisiert.',
  detail1:'Vorhandene Zugangsdaten und Volumes bleiben erhalten.',
  detail2:'Der Betriebsmodus wird aus der bestehenden Installation übernommen.',
  detail3:'Lokale Updates benötigen eine ausdrückliche Unterbrechungsfreigabe.',
  detail4:'Fedora-Updates bleiben durch Gateway und Wartungs-Token geschützt.',
  back:'Enter/Esc: Zurück',
  running:'Container werden gebaut und eingerichtet',
  runningGateway:'Wartungsupdate und Core-Prüfung laufen',
  runningDind:'Docker-in-Docker wird aktualisiert und geprüft',
  log:'Aktuelle Docker-Ausgabe',
  success:'Docker-Container wurden gestartet',
  failure:'Update fehlgeschlagen — Diagnose beachten',
  runningPlain:'Update läuft:',
  succeededPlain:'Update-Schritt erfolgreich.',
  failedPlain:'Update-Schritt fehlgeschlagen.',
  containers:'Containerereignisse',elapsed:'Vergangene Zeit',
  manual:'Weitere Details: ./nelvi.sh update --plain (nur bei erneutem bewusstem Update) oder Docker-Protokolle.'
}:{
  title:'Nelvi · Update configuration',version:'Target version',engine:'Container engine',mode:'Operating mode',profile:'Update path',
  host:'Docker Compose (host)',dind:'Docker-in-Docker','install-dind':'Docker-in-Docker',command:'Docker',gateway:'Fedora gateway',
  local:'Local / development',production:'Production / maintenance approval',
  workspace:'Workspace',compose:'Workspace + Compose',
  start:'Start update',details:'Safety information',cancel:'Cancel',
  help:'↑/↓ Select   Enter Confirm   Esc Cancel',
  warning:'Warning: Active sessions may be interrupted.',
  explanation:'Only the existing containers and volumes will be updated.',
  detail1:'Existing credentials and volumes are preserved.',
  detail2:'The operating mode is inherited from the installation.',
  detail3:'Local updates require explicit approval to interrupt sessions.',
  detail4:'Fedora updates remain subject to gateway and maintenance-token checks.',
  back:'Enter/Esc: Back',
  running:'Building and starting Docker containers',
  runningGateway:'Maintenance deployment and Core verification running',
  runningDind:'Updating and verifying Docker-in-Docker',
  log:'Recent Docker output',
  success:'Docker containers started',
  failure:'Update failed — see diagnostic output',
  runningPlain:'Update running:',
  succeededPlain:'Update step succeeded.',
  failedPlain:'Update step failed.',
  containers:'Container events',elapsed:'Elapsed',
  manual:'For details, inspect Docker logs or rerun deliberately with ./nelvi.sh update --plain.'
};

const tty=Boolean(process.stdin.isTTY&&process.stdout.isTTY&&process.stdout.columns>=69&&process.stdout.rows>=18&&process.env.TERM!=='dumb');
// Render only in this CLI; web Workspace CSS and Docker behavior are untouched.
const clean=text=>String(text).replace(/\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07]*(?:\x07|\x1b\\))/g,'').replace(/[\x00-\x1f\x7f]/g,' ').replace(/\s+/g,' ').trim();
const shrink=(text,max)=>{
  const chars=[...clean(text)];
  return chars.length>max?chars.slice(0,Math.max(0,max-1)).join('')+'…':chars.join('');
};
let screen=null;
const printScreen=(lines,footer)=>screen.render(lines,{title:`${labels.title} · ${version}`,footer});
const niceMode=labels[mode]||mode;
const niceEngine=labels[engine]||engine;
const niceProfile=labels[profile]||profile;

async function confirm(){
  if(!tty){console.error('Interactive update menu requires an interactive terminal.');process.exitCode=2;return;}
  let selected=2; // Safe default: Enter alone never authorizes deployment.
  let detail=false;
  const entries=[labels.start,labels.details,labels.cancel];
  let lastFrame;
  const draw=()=>{
    const lines=[
      '',
      {text:`  ${labels.version}: ${version}`,kind:'status'},
      `  ${labels.engine}: ${niceEngine}`,
      `  ${labels.mode}: ${niceMode}`,
      `  ${labels.profile}: ${niceProfile}`,
      '',
      {text:`  ${labels.warning}`,kind:'warning'},
      {text:`  ${labels.explanation}`,kind:'muted'},
      '',
      ...(detail?[
        `  ${labels.detail1}`,`  ${labels.detail2}`,
        `  ${labels.detail3}`,`  ${labels.detail4}`,'',
        {text:`  ${labels.back}`,kind:'muted'}
      ]:entries.map((option,i)=>({
        text:`    ${i===selected?'❯':' '}  ${option}`,
        kind:i===selected?'selected':'body'
      }))),
      ''
    ];
    lastFrame=printScreen(lines,detail?labels.back:labels.help);
  };
  await new Promise(resolve=>{
    const finish=ok=>{screen.close();resolve(ok);};
    const onKey=(_,key={})=>{
      if(key.ctrl&&key.name==='c')return finish(false);
      if(key.name==='escape') {if(detail){detail=false;draw();}else finish(false);return;}
      if(detail) {if(key.name==='return'||key.name==='space'){detail=false;draw();}return;}
      if(key.name==='up'||key.name==='k'||key.name==='backtab'){selected=(selected+2)%3;draw();return;}
      if(key.name==='down'||key.name==='j'||key.name==='tab'){selected=(selected+1)%3;draw();return;}
      if(key.name==='return'||key.name==='space') {
        if(selected===0)return finish(true);
        if(selected===1){detail=true;draw();return;}
        finish(false);
      }
    };
    screen=createTuiSession({onKey});draw();
  }).then(ok=>{if(!ok)process.exitCode=1;});
}

function commandSpec(){
  const cwd=process.env.ROOT||process.cwd();
  const env={...process.env,ROOT:cwd};
  if(engine==='command'){
    // Presentation of build-app.sh's exact existing Docker command, no shell eval.
    const delimiter=args.indexOf('--');
    const external=delimiter>=0?args.slice(delimiter+1):[];
    if(external[0]!=='docker'||external.length<2)throw Error('Expected docker command after --');
    return {cmd:'docker',args:external.slice(1),cwd,env};
  }
  throw Error(`Unsupported update engine: ${engine}`);
}
function elapsedText(start){
  const seconds=Math.floor((Date.now()-start)/1000);
  return `${String(Math.floor(seconds/60)).padStart(2,'0')}:${String(seconds%60).padStart(2,'0')}`;
}
function indeterminateBar(tick,width=31){
  const trail=7;
  const pos=tick%Math.max(1,width+trail);
  return [...Array(width)].map((_,i)=> i<=pos&&i>pos-trail?'█':'░').join('');
}
async function run(){
  const spec=commandSpec();
  const title=engine==='gateway'?labels.runningGateway:['dind','install-dind'].includes(engine)?labels.runningDind:labels.running;
  if(!tty)console.log(`${labels.runningPlain} ${title}`);
  let last=[],started=new Set(),buffer='',ticks=0,ended=false,exitCode=1;
  const startedAt=Date.now();
  const takeLine=raw=>{
    const line=clean(raw);
    if(!line)return;
    last.push(shrink(line,76));
    if(last.length>7)last=last.slice(-7);
    // This is a count of observed Docker events, not a fabricated denominator.
    const match=/\bContainer\s+([^\s]+)\s+(?:Started|Healthy|Running|Recreated)\b/i.exec(line);
    if(match)started.add(match[1]);
    if(!tty)process.stdout.write(line+'\n');
  };
  const collect=chunk=>{
    buffer+=chunk.toString('utf8');
    const parts=buffer.split(/[\r\n]/);
    buffer=parts.pop()||'';
    for(const line of parts)takeLine(line);
    if(buffer.length>8192){takeLine(buffer.slice(0,8192));buffer='';}
  };
  let lastFrame;
  const render=()=>{
    if(!tty)return;
    const maxLines=Math.max(0,Math.min(7,process.stdout.rows-19));
    const recent=last.slice(-maxLines);
    const status=ended?(exitCode===0?labels.success:labels.failure):title;
    const bar=ended?(exitCode===0?'█'.repeat(31):'▒'.repeat(31)):indeterminateBar(ticks);
    const lines=[
      '',{text:`  ${labels.version}: ${version}`,kind:'status'},
      `  ${labels.engine}: ${niceEngine}   ·   ${labels.mode}: ${niceMode}`,
      '',{text:`  ${status}`,kind:ended?(exitCode===0?'good':'bad'):'status'},
      {text:`  [${bar}]`,kind:'bar'},
      `  ${labels.elapsed}: ${elapsedText(startedAt)}${action==='build'?'':`   ·   ${labels.containers}: ${started.size}`}`,
      '',
      {text:`  ${labels.log}:`,kind:'status'},
      ...recent.map(x=>({text:'  '+x,kind:'muted'})),
      '',...(ended&&exitCode!==0?[{text:`  ${labels.manual}`,kind:'warning'}]:[])
    ];
    lastFrame=printScreen(lines,ended?(exitCode===0?labels.success:labels.failure):'');
  };
  // Failing to load Terminal-Kit must not start a destructive/irreversible host command.
  // Open the presentation before spawning the canonical deployment child.
  if(tty)screen=createTuiSession({enableInput:false});
  let child;
  try{
    child=spawn(spec.cmd,spec.args,{
      cwd:spec.cwd,env:spec.env,stdio:['inherit','pipe','pipe'],
      detached:process.platform!=='win32'
    });
  }catch(error){
    screen?.close();console.error(error);
    process.exitCode=1;return;
  }
  child.stdout.on('data',collect);
  child.stderr.on('data',collect);
  const timer=tty?setInterval(()=>{ticks++;render();},150):null;
  if(tty)render();
  const signals=['SIGINT','SIGTERM'];
  const forward=signal=>{
    if(child.pid){
      try{if(process.platform==='win32')child.kill(signal);else process.kill(-child.pid,signal);}catch{child.kill(signal);}
    }
  };
  const handlers=signals.map(signal=>{const fn=()=>forward(signal);process.on(signal,fn);return [signal,fn];});
  exitCode=await new Promise(resolve=>{
    child.once('error',error=>{takeLine(error.message);resolve(1);});
    child.once('close',(code,signal)=>resolve(signal?128+(signal==='SIGINT'?2:15):code??1));
  });
  if(buffer){takeLine(buffer);buffer='';}
  ended=true;
  if(timer)clearInterval(timer);
  for(const [signal,handler] of handlers)process.off(signal,handler);
  render();
  if(tty)screen.close();
  else console.log(exitCode===0?labels.succeededPlain:labels.failedPlain);
  process.exitCode=exitCode;
}

if(action==='install') {
  labels.title=de?'Nelvi · Installation':'Nelvi · Installation';
  labels.running=de?'Docker-Container werden eingerichtet':'Setting up Docker containers';
  labels.runningDind=de?'Docker-in-Docker wird eingerichtet':'Setting up Docker-in-Docker';
  labels.success=de?'Installationsschritt abgeschlossen':'Installation step complete';
  labels.failure=de?'Installation fehlgeschlagen — Diagnose beachten':'Installation failed — see diagnostics';
  labels.runningPlain=de?'Installation läuft:':'Installation running:';
  labels.succeededPlain=de?'Installationsschritt erfolgreich.':'Installation step succeeded.';
  labels.failedPlain=de?'Installationsschritt fehlgeschlagen.':'Installation step failed.';
}
if(action==='build') {
  labels.title=de?'Nelvi · macOS-App erstellen':'Nelvi · Build macOS app';
  labels.running=step==='image'?(de?'Docker-Builder-Image erstellen':'Building Docker image'):(de?'macOS-App-Pakete erstellen':'Creating macOS application bundles');
  labels.success=de?'Build-Schritt abgeschlossen':'Build step complete';
  labels.failure=de?'Build-Schritt fehlgeschlagen':'Build step failed';
  labels.runningPlain=de?'Build läuft:':'Build running:';
  labels.succeededPlain=de?'Build-Schritt erfolgreich.':'Build step succeeded.';
  labels.failedPlain=de?'Build-Schritt fehlgeschlagen.':'Build step failed.';
}
if(command==='confirm'){console.error('Use ./nelvi.sh for installation and updates.');process.exitCode=2;}
else if(command==='run'&&action==='build'&&engine==='command')await run();
else {console.error('Usage: update-console.mjs confirm|run [--lang=de|en] --action=build --engine=command');process.exitCode=2;}
