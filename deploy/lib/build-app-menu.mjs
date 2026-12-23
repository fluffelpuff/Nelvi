#!/usr/bin/env node
/** Build-time-only Nelvi desktop configuration wizard. Never changes a running client.
 * Product default: English. German is available only through --lang=de / LANGUAGE=de.
 */
import {writeFileSync} from 'node:fs';
import {createTuiSession} from './nelvi-terminal-kit.mjs';

const env=process.env;
const output=env.NELVI_BUILD_MENU_OUT;
if (!output || !process.stdin.isTTY || !process.stdout.isTTY) {
  console.error('Nelvi build wizard requires an interactive terminal and output path.');
  process.exit(2);
}
const language=env.LANGUAGE==='de'?'de':'en';
const words={
  en:{title:'Nelvi · Build desktop app',mode:'Delivery mode',url:'Nelvi Core address',platform:'Target platform',arch:'Architecture',summary:'Summary',
    arm:'ARM64',intel:'x64 / Intel/AMD',both:'Both architectures',freebsd:'FreeBSD (experimental)',
    serverside:'Serverside (loaded from Core)',clientside:'Clientside (local Workspace)',
    urlPrompt:'Core address (without path or credentials):',edit:'Edit input · Enter Continue · Esc Back',
    modeSummary:'Delivery mode',coreSummary:'Nelvi Core',platformSummary:'Target platform',archSummary:'Architecture',
    freebsdRequired:'FreeBSD requires system Electron 44; no bundled binary.',
    fixed:'Mode and address are fixed into the application at build time.',
    build:'Start build',back:'Back',cancel:'Cancel',
    modeInfo:'Your selection is embedded in the native app at build time.',
    platformInfo:'One Workspace codebase for all platforms.',
    serverChoice:'Serverside – Core provides Workspace',clientChoice:'Clientside – local Workspace',
    freebsdInfo:'FreeBSD uses a separate system Electron port.',
    helpSummary:'↑/↓ Select   Enter Confirm   Esc Back',helpNormal:'↑/↓ Select   Enter Continue   Esc Back',helpUrl:'Enter Continue   Esc Back',
    invalidOrigin:'Enter a valid http(s) Core address.',invalidCore:'Invalid Core address.',freebsdX64:'This builder currently supports FreeBSD x64 only.'},
  de:{title:'Nelvi · App erstellen',mode:'Betriebsmodus',url:'Nelvi-Core-Adresse',platform:'Zielplattform',arch:'Architektur',summary:'Zusammenfassung',
    arm:'ARM64',intel:'x64 / Intel/AMD',both:'Beide Architekturen',freebsd:'FreeBSD (experimentell)',
    serverside:'Serverside (vom Core geladen)',clientside:'Clientside (Workspace lokal)',
    urlPrompt:'Core-Adresse (ohne Pfad oder Zugangsdaten):',edit:'Eingabe ändern · Enter Weiter · Esc Zurück',
    modeSummary:'Betriebsmodus',coreSummary:'Nelvi-Core',platformSummary:'Zielplattform',archSummary:'Architektur',
    freebsdRequired:'FreeBSD: System-Electron 44 erforderlich, kein eingebautes Binary.',
    fixed:'Modus und Adresse bleiben nach dem Build fest eingestellt.',
    build:'Build starten',back:'Zurück',cancel:'Abbrechen',
    modeInfo:'Auswahl wird fest in die native App eingebaut.',
    platformInfo:'Eine Workspace-Codebasis für alle Plattformen.',
    serverChoice:'Serverside – Core liefert Workspace',clientChoice:'Clientside – Workspace lokal',
    freebsdInfo:'FreeBSD nutzt einen gesonderten System-Electron-Port.',
    helpSummary:'↑/↓ Auswahl   Enter Bestätigen   Esc Zurück',helpNormal:'↑/↓ Auswahl   Enter Weiter   Esc Zurück',helpUrl:'Enter Weiter   Esc Zurück',
    invalidOrigin:'Bitte eine gültige http(s)-Core-Adresse eingeben.',invalidCore:'Core-Adresse ist ungültig.',freebsdX64:'FreeBSD unterstützt in diesem Builder nur x64.'}
};
const t=words[language];
const state={
  mode:env.NELVI_BUILD_MENU_MODE || 'serverside',
  url:env.NELVI_BUILD_MENU_URL || 'http://localhost:8080',
  platform:env.NELVI_BUILD_MENU_PLATFORM || 'mac',
  arch:env.NELVI_BUILD_MENU_ARCH || 'both'
};
const supplied={mode:env.NELVI_BUILD_MENU_SEEN_MODE==='1',url:env.NELVI_BUILD_MENU_SEEN_URL==='1',
  platform:env.NELVI_BUILD_MENU_SEEN_PLATFORM==='1',arch:env.NELVI_BUILD_MENU_SEEN_ARCH==='1'};
const screens=['mode','url','platform','arch'].filter(key=>!supplied[key]).concat('summary');
const platformLabels={mac:'macOS',windows:'Windows',linux:'Linux',freebsd:t.freebsd};
const archLabels={arm64:t.arm,x64:t.intel,both:t.both};
const choices=key=>key==='mode'?['serverside','clientside']:key==='platform'?['mac','windows','linux','freebsd']:
  key==='arch'?(state.platform==='freebsd'?['x64']:['both','arm64','x64']):[];
function parseOrigin(value){
  try{const u=new URL(value.trim());return ['http:','https:'].includes(u.protocol)&&!u.username&&!u.password&&u.pathname==='/'&&!u.search&&!u.hash;}catch{return false;}
}
let index=0,selected=0,error='';
function step(){return screens[index];}
function setSelected(){if(step()==='summary'){selected=2;return;}const opts=choices(step());selected=Math.max(0,opts.indexOf(state[step()]));}
setSelected();
function displayValue(key){
  if(key==='platform')return platformLabels[state.platform]||state.platform;
  if(key==='arch')return archLabels[state.arch]||state.arch;
  if(key==='mode')return t[state.mode]||state.mode;
  return state.url;
}
function draw(){
  const key=step(),rows=[''];
  rows.push({text:`  ${index+1} / ${screens.length}    ${t[key]}`,kind:'status'},'');
  if(key==='url'){
    rows.push(`  ${t.urlPrompt}`,'',`  ${state.url}▌`,'',{text:`  ${t.edit}`,kind:'muted'});
  }else if(key==='summary'){
    rows.push(`  ${t.modeSummary}:     ${displayValue('mode')}`);
    rows.push(`  ${t.coreSummary}:        ${displayValue('url')}`);
    rows.push(`  ${t.platformSummary}:     ${displayValue('platform')}`);
    rows.push(`  ${t.archSummary}:       ${displayValue('arch')}`);
    rows.push('');
    if(state.platform==='freebsd')rows.push({text:`  ${t.freebsdRequired}`,kind:'warning'});
    rows.push({text:`  ${t.fixed}`,kind:'muted'},'');
    rows.push(...[t.build,t.back,t.cancel].map((text,i)=>({text:`    ${selected===i?'❯':' '}  ${text}`,kind:selected===i?'selected':'body'})));
  }else{
    if(key==='mode')rows.push({text:`  ${t.modeInfo}`,kind:'muted'},'');
    if(key==='platform')rows.push({text:`  ${t.platformInfo}`,kind:'muted'},'');
    rows.push(...choices(key).map((value,i)=>({text:`    ${selected===i?'❯':' '}  ${key==='arch'?archLabels[value]:key==='platform'?platformLabels[value]:value==='serverside'?t.serverChoice:t.clientChoice}`,kind:selected===i?'selected':'body'})));
    if(key==='platform')rows.push('',{text:`  ${t.freebsdInfo}`,kind:'muted'});
  }
  if(error)rows.push('',{text:`  ${error}`,kind:'bad'});
  rows.push('');
  session.render(rows,{
    title:`${t.title}   ·   ${env.NELVI_BUILD_MENU_VERSION||'DEV'}`,
    footer:key==='summary'?t.helpSummary:key==='url'?t.helpUrl:t.helpNormal});
}
function exit(code){session.close();process.exit(code);}
function next(){
  error='';
  if(step()==='url'&&!parseOrigin(state.url)){error=t.invalidOrigin;draw();return;}
  if(step()==='platform'&&state.platform==='freebsd'&&!supplied.arch)state.arch='x64';
  if(step()==='arch'&&state.platform!=='freebsd'&&!choices('arch').includes(state.arch))state.arch='both';
  if(index<screens.length-1){index++;setSelected();draw();}
}
function back(){error='';if(index===0)return exit(1);index--;setSelected();draw();}
function finish(){
  if(!parseOrigin(state.url)){error=t.invalidCore;draw();return;}
  if(state.platform==='freebsd'&&state.arch!=='x64'){error=t.freebsdX64;draw();return;}
  for(const key of ['url','mode','platform','arch'])if(/[\r\n\0]/.test(state[key]))return exit(2);
  writeFileSync(output,[state.url,state.mode,state.platform,state.arch].join('\n')+'\n',{mode:0o600});
  exit(0);
}
function activateSummary(){if(selected===0)finish();else if(selected===1)back();else exit(1);}
function onKey(char,key={}){
  if(key.ctrl&&key.name==='c')return exit(1);
  if(key.name==='escape')return back();
  const current=step();
  if(current==='url'){
    if(key.name==='return')return next();
    if(key.name==='backspace'||key.name==='delete')state.url=state.url.slice(0,-1);
    else if(key.ctrl&&key.name==='u')state.url='';
    else if(char&&!key.ctrl&&!key.meta&&!key.sequence?.startsWith('\x1b')&&/^[\x20-\x7e]+$/.test(char))state.url=(state.url+char).slice(0,240);
    error='';draw();return;
  }
  if(key.name==='up'||key.name==='k'||key.name==='backtab'){
    const count=current==='summary'?3:choices(current).length;selected=(selected+count-1)%count;
  }else if(key.name==='down'||key.name==='j'||key.name==='tab'){
    selected=(selected+1)%(current==='summary'?3:choices(current).length);
  }else if(key.name==='return'||key.name==='space'){
    if(current==='summary')return activateSummary();
    state[current]=choices(current)[selected];next();return;
  }else return;
  draw();
}
const session=createTuiSession({onKey});
process.on('SIGTERM',()=>exit(1));
draw();
