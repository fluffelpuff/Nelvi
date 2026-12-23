import http from "node:http";
import { pipeline } from "node:stream/promises";
import { AsyncLocalStorage } from "node:async_hooks";
const invocationToken = new AsyncLocalStorage();

const PROTOCOL = "nelvi.service/1";
const MAX_BYTES = 1024 * 1024;

export class NelviClient {
  constructor() {
    this.endpoint = process.env.NELVI_CORE_URL;
    this.token = process.env.NELVI_SERVICE_TOKEN;
    if (!this.endpoint || !this.token) throw new Error("NELVI_CORE_URL and NELVI_SERVICE_TOKEN are required");
    const url = new URL(this.endpoint);
    if (url.protocol !== "http:" || !url.hostname || url.pathname !== "/_nelvi/internal/services/host-call" || url.username || url.password || url.search || url.hash) throw new Error("NELVI_CORE_URL is invalid");
    this.fileServiceURL = process.env.NELVI_FILE_SERVICE_URL || "";
    if (this.fileServiceURL) {
      const fileURL = new URL(this.fileServiceURL);
      if (fileURL.protocol !== "http:" || !fileURL.hostname || (fileURL.pathname !== "/" && fileURL.pathname !== "") || fileURL.username || fileURL.password || fileURL.search || fileURL.hash) throw new Error("NELVI_FILE_SERVICE_URL is invalid");
      this.fileServiceURL = fileURL.origin;
    }
  }
  async call(method, params = {}) {
    if (typeof method !== "string" || !method.trim()) throw new Error("host-call method is required");
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 10000);
    try {
      const body = JSON.stringify({ method, params });
      if (Buffer.byteLength(body) > MAX_BYTES) throw new Error("host-call request exceeds 1 MiB");
      const response = await fetch(this.endpoint, { method: "POST", redirect: "manual", signal: controller.signal,
        headers: { Authorization: "Bearer " + (invocationToken.getStore() || this.token), "Content-Type": "application/json", Accept: "application/json" }, body });
      const reader = response.body?.getReader();
      const chunks = []; let size = 0;
      if (reader) { while (true) { const part = await reader.read(); if (part.done) break; size += part.value.byteLength; if (size > MAX_BYTES) { await reader.cancel(); throw new Error("host-call response exceeds 1 MiB"); } chunks.push(Buffer.from(part.value)); } }
      const envelope = JSON.parse(Buffer.concat(chunks).toString("utf8"));
      if (!response.ok || envelope.ok !== true) throw new Error(envelope.message || "host call failed (HTTP " + response.status + ")");
      return envelope.result ?? null;
    } finally { clearTimeout(timeout); }
  }
  async config() { const result = await this.call("config.get"); return result?.values || {}; }
  async resolveSecret(alias, encoding = "utf8") { const result = await this.call("secrets.resolve", { alias, encoding }); return result?.value; }
  async getData(key) { return this.call("data.get", { key }); }
  async setData(key, value) { return this.call("data.set", { key, value }); }
  async deleteData(key) { return this.call("data.delete", { key }); }
  async invokeService(serviceId, method, params = {}) { return this.call("services.invoke", { serviceId, method, params }); }
  async startWorker(workerId, input = null) { return this.call("worker.start", { workerId, input }); }
  async publishEvent(topic, data) { return this.call("events.publish", { topic, data }); }
  async createNotification(title, body, tone = "info") { return this.call("notification.create", { title, body, tone }); }
  _fileTransferURL(path) {
    if (!this.fileServiceURL) throw new Error("File Service access is unavailable; declare nelvi.files.use in service.json");
    if (path !== "/_nelvi/internal/files/upload" && path !== "/_nelvi/internal/files/download") throw new Error("unexpected File Service transfer path");
    const target = new URL(path, this.fileServiceURL);
    if (target.origin !== this.fileServiceURL || target.pathname !== path || target.search || target.hash) throw new Error("File Service transfer URL escaped the configured endpoint");
    return target;
  }
  async fileRoots() { return this.call("files.roots"); }
  async listFiles(path = "") { return this.call("files.list", { path }); }
  async statFile(selector) { return this.call("files.stat", selector); }
  async createFileFolder(path) { return this.call("files.folder.create", { path }); }
  async moveFile(selector, destination) { return this.call("files.move", { ...selector, path: destination }); }
  async deleteFile(selector) { return this.call("files.delete", selector); }
  async listFileVersions(selector) { return this.call("files.versions.list", selector); }
  async restoreFileVersion(selector, version) { return this.call("files.versions.restore", { ...selector, version }); }
  async _fileTransfer(method, path, token, source, size) {
    const endpoint = this._fileTransferURL(path);
    return new Promise((resolve, reject) => {
      const headers = { Authorization: "NelviFile " + token };
      if (source !== undefined) { headers["Content-Type"] = "application/octet-stream"; headers["Content-Length"] = String(size); }
      const request = http.request(endpoint, { method, headers }, resolve);
      request.setTimeout(30000, () => request.destroy(new Error("File Service transfer timed out")));
      request.once("error", reject);
      if (source === undefined) request.end();
      else if (Buffer.isBuffer(source) || source instanceof Uint8Array) request.end(Buffer.from(source));
      else if (source && typeof source.pipe === "function") { source.once("error", reject); source.pipe(request); }
      else { request.destroy(new Error("upload source must be a Buffer, Uint8Array or readable stream")); }
    });
  }
  async uploadFile(path, source, size, options = {}) {
    if (!Number.isSafeInteger(size) || size < 0) throw new Error("file upload size must be a non-negative safe integer");
    this._fileTransferURL("/_nelvi/internal/files/upload");
    const ticket = await this.call("files.upload.create", { path, size, sha256: options.sha256 || "", overwrite: options.overwrite === true });
    if (ticket?.method !== "PUT" || typeof ticket.transferToken !== "string" || !ticket.transferToken) throw new Error("File Service returned an invalid upload ticket");
    const response = await this._fileTransfer("PUT", ticket.uploadUrl, ticket.transferToken, source, size);
    const chunks = []; let bytes = 0;
    for await (const chunk of response) { bytes += chunk.length; if (bytes > MAX_BYTES) { response.destroy(); throw new Error("File Service response exceeds 1 MiB"); } chunks.push(chunk); }
    const raw = Buffer.concat(chunks).toString("utf8");
    if (response.statusCode !== 201) throw new Error("File Service upload failed (HTTP " + response.statusCode + "): " + raw.slice(0, 512));
    return JSON.parse(raw);
  }
  async downloadFile(selector, destination, version = 0) {
    this._fileTransferURL("/_nelvi/internal/files/download");
    const ticket = await this.call("files.download.create", { ...selector, ...(version > 0 ? { version } : {}) });
    if (typeof ticket?.transferToken !== "string" || !ticket.transferToken) throw new Error("File Service returned an invalid download ticket");
    const response = await this._fileTransfer("GET", ticket.downloadUrl, ticket.transferToken);
    if (response.statusCode !== 200) {
      const chunks = []; let bytes = 0;
      for await (const chunk of response) { bytes += chunk.length; if (bytes > MAX_BYTES) { response.destroy(); throw new Error("File Service error response exceeds 1 MiB"); } chunks.push(chunk); }
      throw new Error("File Service download failed (HTTP " + response.statusCode + "): " + Buffer.concat(chunks).toString("utf8").slice(0, 512));
    }
    await pipeline(response, destination);
    return ticket.file;
  }
}

export async function serve(handler) {
  const port = Number.parseInt(process.env.NELVI_SERVICE_API_PORT || "", 10);
  if (!Number.isInteger(port) || port < 1024 || port > 65535) throw new Error("NELVI_SERVICE_API_PORT is missing or invalid");
  const server = http.createServer(async (req, res) => {
    const sendJSON = (payload) => {
      const body = Buffer.from(JSON.stringify(payload));
      if (body.length > MAX_BYTES) { res.writeHead(500).end("service response exceeds 1 MiB"); return; }
      res.writeHead(200, { "Content-Type": "application/json; charset=utf-8", "Content-Length": body.length }).end(body);
    };
    res.setHeader("Cache-Control", "no-store");
    res.setHeader("X-Content-Type-Options", "nosniff");
    if (req.method !== "POST") { res.writeHead(405, { Allow: "POST" }).end("method not allowed"); return; }
    if (req.url !== "/v1/invoke") { res.writeHead(404).end("not found"); return; }
    if ((req.headers["content-type"] || "").split(";")[0].trim().toLowerCase() !== "application/json") { res.writeHead(415).end("application/json required"); return; }
    let requestId = "";
    try {
      const chunks = []; let size = 0;
      for await (const chunk of req) { size += chunk.length; if (size > MAX_BYTES) { res.writeHead(413).end("request too large"); return; } chunks.push(chunk); }
      const call = JSON.parse(Buffer.concat(chunks).toString("utf8"));
      requestId = typeof call.id === "string" ? call.id : "";
      if (call.protocol !== PROTOCOL || call.type !== "invoke" || typeof call.id !== "string" || !call.id || typeof call.method !== "string" || !call.method) throw new Error("invalid invocation envelope");
      const result = await invocationToken.run(req.headers["x-nelvi-service-invocation"] || "", () => handler({ ...call, params: call.params || {} }));
      sendJSON({ protocol: PROTOCOL, type: "result", id: call.id, result: result ?? null });
    } catch (error) {
      if (!res.headersSent) sendJSON({ protocol: PROTOCOL, type: "error", id: requestId, error: { code: "SERVICE_HANDLER_FAILED", message: String(error?.message || "service handler failed").slice(0, 512) } });
      else res.destroy();
    }
  });
  server.headersTimeout = 5000;
  server.requestTimeout = 10000;
  server.keepAliveTimeout = 5000;
  server.maxHeadersCount = 64;
  await new Promise((resolve, reject) => { server.once("error", reject); server.listen(port, "0.0.0.0", resolve); });
  const close = () => server.close();
  process.once("SIGTERM", close); process.once("SIGINT", close);
  await new Promise(resolve => server.once("close", resolve));
}
