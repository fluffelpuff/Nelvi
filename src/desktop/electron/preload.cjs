const { contextBridge, ipcRenderer } = require('electron');

const arg = name => {
  const prefix = `--${name}=`;
  const item = process.argv.find(value => value.startsWith(prefix));
  return item ? item.slice(prefix.length) : '';
};

const serverUrl = arg('nelvi-server-url');
const websocketUrl = arg('nelvi-websocket-url');
const cacheAvailable = arg('nelvi-app-cache') === 'enabled';
if (!/^https?:\/\//.test(serverUrl)) throw new Error('Nelvi desktop build has no valid server URL.');
if (!/^wss?:\/\//.test(websocketUrl)) throw new Error('Nelvi desktop build has no valid websocket URL.');

contextBridge.exposeInMainWorld('__NELVI_DESKTOP_BRIDGE__', Object.freeze({
  version: 1,
  serverUrl,
  websocketUrl,
  installationId: arg('nelvi-installation-id') || undefined,
  platform: process.platform,
  readSessionToken: () => ipcRenderer.invoke('nelvi:session:read'),
  writeSessionToken: token => ipcRenderer.invoke('nelvi:session:write', String(token || '')),
  clearSessionToken: () => ipcRenderer.invoke('nelvi:session:clear'),
  ...(cacheAvailable ? {
    readAppResourceCache: key => ipcRenderer.invoke('nelvi:app-cache:read', key),
    writeAppResourceCache: (key, value) => ipcRenderer.invoke('nelvi:app-cache:write', key, value)
  } : {})
}));

// Only the real macOS Electron process gets a dedicated title drag region.
// This is deliberately separate from the existing Workspace topbar so that
// browser/PWA navigation, app actions and layouts remain unchanged.
if (process.platform === 'darwin') {
  const installNativeTitleStrip = () => {
    if (!document.body || document.getElementById('nelvi-native-title-strip')) return;
    const strip = document.createElement('div');
    strip.id = 'nelvi-native-title-strip';
    strip.setAttribute('aria-hidden', 'true');
    document.body.prepend(strip);
  };
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', installNativeTitleStrip, { once: true });
  } else {
    installNativeTitleStrip();
  }
}
