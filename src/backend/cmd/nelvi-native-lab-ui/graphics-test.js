const start=document.querySelector('#ngw-start'),stop=document.querySelector('#ngw-stop'),mode=document.querySelector('#ngw-renderer'),surface=document.querySelector('#ngw-screen'),status=document.querySelector('#ngw-status'),details=document.querySelector('#ngw-details');
let module, running=false;
start.addEventListener('click',async()=>{
 if(running)return;running=true;start.disabled=stop.disabled=mode.disabled=true;status.textContent='Testdaten werden aus dem Go-Quellcode gebaut …';details.textContent='';
 try{
  module?.stopLabTest();surface.replaceChildren();
  const response=await fetch('ngw-test/prepare',{method:'POST',credentials:'same-origin'});const result=await response.json();details.textContent=result.output||'';if(!response.ok||!result.ok)throw Error('Vorbereitung fehlgeschlagen');
  module=await import('./ngw-test/build/tools/native-graphics/ngw-lab-test.js');
  if(!result.version||module.labVersion!==result.version)throw Error(`NGW-Versionskonflikt: Lab ${result.version||'unbekannt'}, Testmodul ${module.labVersion||'unbekannt'}. Lab aus der richtigen entpackten Version neu starten.`);
  details.textContent+=`\nNGW-Modul ${module.labVersion} · Renderer-Auswahl ${mode.value}`;status.textContent='NGS-Dekodierung und tatsächlicher Renderpuffer werden geprüft …';
  const proof=await module.runLabTest(surface,mode.value);
  const labels={passed:'Bestanden',failed:'Fehlgeschlagen',unverified:'Nicht verifizierbar'};
  status.textContent=`Protokoll und Rekonstruktion bestanden · Render-Readback: ${labels[proof.readback]} · ${proof.backend} · ${proof.frames} Frames · ${proof.acks} ACKs`;
  details.textContent+=`\n${proof.protocol}\nNGS-Daten und NGW-Rekonstruktion: Full und Damage bytegenau geprüft.\n`+proof.references.map(r=>`${r.backend} Browser-Referenz: ${r.detail}`).join('\n')+'\n'+proof.rendered.map(f=>`${f.backend} ${f.frame}: ${labels[f.status]} · ${f.detail}`).join('\n')+'\nBrowser-API, kein Nachweis einer physischen Server-GPU.';
 }catch(e){module?.stopLabTest();status.textContent='Nicht bestanden / nicht verfügbar';details.textContent+=`\n${e?.message||String(e)}`;}
 finally{running=false;start.disabled=stop.disabled=mode.disabled=false;}
});
stop.addEventListener('click',()=>{module?.stopLabTest();surface.replaceChildren();status.textContent='Testanzeige geschlossen';});
window.addEventListener('pagehide',()=>module?.stopLabTest());
