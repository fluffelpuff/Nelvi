(() => {
  const PROTOCOL = 'nelvi-app/1';
  let port = null;
  let context = null;
  let seq = 0;
  const pending = new Map();
  const eventHandlers = new Map();
  const ready = new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('Nelvi App Host antwortet nicht.')), 10000);
    window.addEventListener('message', event => {
      if (event.source !== window.parent || event.data?.type !== 'nelvi.host.init' || event.data?.protocol !== PROTOCOL || !event.ports?.[0]) return;
      port = event.ports[0]; context = event.data.context || {};
      port.onmessage = onMessage; port.start?.(); port.postMessage({type:'app.ready'});
      clearTimeout(timer); resolve(context);
    });
  });
  function onMessage(event) {
    const message = event.data || {};
    if (message.type === 'response' && pending.has(message.id)) {
      const p = pending.get(message.id); pending.delete(message.id);
      message.ok ? p.resolve(message.result) : p.reject(Object.assign(new Error(message.error?.message || 'Nelvi App API Fehler'), { code: message.error?.code, details: message.error?.details }));
    } else if (message.type === 'event') {
      (eventHandlers.get(message.topic) || []).forEach(fn => { try { fn(message.data, message); } catch (e) { console.error(e); } });
    } else if (message.type === 'host.close-request') {
      const dirty = !!window.NelviApp?.dirty;
      port.postMessage({type:'host.close-response', requestId:message.requestId, allow:!dirty});
    }
  }
  async function send(kind, payload={}) {
    await ready; const id = `app-${Date.now().toString(36)}-${(++seq).toString(36)}`;
    return new Promise((resolve,reject) => { pending.set(id,{resolve,reject}); port.postMessage({protocol:PROTOCOL,type:'request',id,kind,...payload}); });
  }
  const api = {
    ready,
    get context(){ return context; },
    get currentUser(){ return context?.user || null; },
    permissions:{ has:permission => !!context?.permissions?.includes(permission), all:() => [...(context?.permissions||[])] },
    dirty:false,
    rpc:(method,params={}) => send('rpc',{method,params}),
    entities:{
      query:(type,options={}) => send('rpc',{method:'entities.query',params:{type,...options}}),
      get:(type,id) => send('rpc',{method:'entities.get',params:{type,id}}),
      create:(type,data) => send('rpc',{method:'entities.create',params:{type,data}}),
      update:(type,id,data,expectedRevision) => send('rpc',{method:'entities.update',params:{type,id,data,expectedRevision}}),
      delete:(type,id,expectedRevision) => send('rpc',{method:'entities.delete',params:{type,id,expectedRevision}})
    },
    commands:{ execute:(command,input={}) => send('rpc',{method:'commands.execute',params:{command,input}}) },
    network:{ request:(options={}) => send('rpc',{method:'network.request',params:options}) },
    files:{
      status:() => send('rpc',{method:'files.status',params:{}}),
      roots:() => send('rpc',{method:'files.roots',params:{}}),
      list:(scope='bundle',path='/',options={}) => send('rpc',{method:'files.list',params:{scope,path,...options}}),
      stat:id => send('rpc',{method:'files.stat',params:{id}}),
      createFolder:(scope,path,options={}) => send('rpc',{method:'files.folder.create',params:{scope,path,...options}}),
      delete:id => send('rpc',{method:'files.delete',params:{id}}),
      move:(id,path) => send('rpc',{method:'files.move',params:{id,path}}),
      versions:id => send('rpc',{method:'files.versions.list',params:{id}}),
      restore:(id,version) => send('rpc',{method:'files.versions.restore',params:{id,version}}),
      upload:(file,options={}) => send('files.upload',{file,scope:options.scope||'bundle',path:options.path||file?.name||'upload.bin',overwrite:!!options.overwrite}),
      download:(id,version) => send('files.download',{id,version:version||0})
    },
    window:{
      setTitle:title => send('window',{action:'setTitle',value:String(title||'')}),
      setIcon:icon => send('window',{action:'setIcon',value:String(icon||'')}),
      setDirty:value => { api.dirty=!!value; return send('window',{action:'setDirty',value:!!value}); },
      minimize:() => send('window',{action:'minimize'}), maximize:() => send('window',{action:'maximize'}), restore:() => send('window',{action:'restore'}), close:() => send('window',{action:'close'})
    },
    notifications:{ show:(message,tone='info') => send('notification',{message:String(message||''),tone}) },
    ui:{ confirm:(options={}) => send('dialog',{action:'confirm',title:String(options.title||'Bestätigen'),message:String(options.message||''),confirmLabel:String(options.confirmLabel||'Bestätigen'),cancelLabel:String(options.cancelLabel||'Abbrechen')}) },
    on:(topic,handler) => {
      const list=eventHandlers.get(topic)||[]; list.push(handler); eventHandlers.set(topic,list);
      send('subscribe',{topic}).catch(console.error);
      return () => { const next=(eventHandlers.get(topic)||[]).filter(x=>x!==handler); eventHandlers.set(topic,next); send('unsubscribe',{topic}).catch(()=>{}); };
    }
  };
  Object.freeze(api.entities); Object.freeze(api.commands); Object.freeze(api.network); Object.freeze(api.files); Object.freeze(api.window); Object.freeze(api.notifications); Object.freeze(api.ui); Object.freeze(api.permissions);
  window.NelviApp = api;
  window.addEventListener('error', event => { try { port?.postMessage({protocol:PROTOCOL,type:'app.crash',message:String(event.message||'Unbehandelter App-Fehler')}); } catch {} });
  window.addEventListener('unhandledrejection', event => { try { port?.postMessage({protocol:PROTOCOL,type:'app.crash',message:String(event.reason?.message||event.reason||'Unbehandelte Promise-Ablehnung')}); } catch {} });
  window.parent.postMessage({protocol:PROTOCOL,type:'nelvi.app.ready'}, '*');
})();
