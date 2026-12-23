const READ_METHODS = new Set(['GET', 'HEAD']);

function normalizeMethod(value) {
  return String(value || 'GET').trim().toUpperCase();
}

function backendProxyPolicy(pathname, method) {
  const path = String(pathname || '');
  const verb = normalizeMethod(method);
  if (path === '/_nelvi/files/upload') {
    return { allowed: verb === 'PUT', allow: 'PUT' };
  }
  if (path === '/_nelvi/files/download') {
    return { allowed: READ_METHODS.has(verb), allow: 'GET, HEAD' };
  }
  if (path.startsWith('/_nelvi/')) {
    return { allowed: READ_METHODS.has(verb), allow: 'GET, HEAD' };
  }
  return { allowed: false, allow: 'GET, HEAD' };
}

function backendProxyRequestInit(request) {
  const method = normalizeMethod(request.method);
  const headers = new Headers(request.headers || {});
  // Chromium owns transport framing for the proxied request. Forwarding these
  // values from the custom-protocol request can produce stale framing metadata.
  headers.delete('host');
  headers.delete('content-length');
  headers.delete('connection');
  const init = { method, headers, redirect: 'follow' };
  if (!READ_METHODS.has(method) && request.body) {
    init.body = request.body;
    // Streaming request bodies require half-duplex in the Fetch contract used
    // by Electron/Chromium. This keeps large uploads streaming instead of buffering.
    init.duplex = 'half';
  }
  return init;
}

module.exports = { backendProxyPolicy, backendProxyRequestInit };
