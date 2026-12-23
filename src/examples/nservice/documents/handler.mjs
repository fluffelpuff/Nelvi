import { createHash } from "node:crypto";
import { Writable } from "node:stream";

function safeName(value) {
  if (typeof value !== "string" || !/^[a-zA-Z0-9_-]{1,40}$/.test(value)) {
    throw new Error("name must contain 1-40 letters, digits, _ or -");
  }
  return value;
}
const filePath = name => `note-${safeName(name)}.txt`;
export function createHandler(nelvi) {
  return async ({ method, params = {} }) => {
    switch (method) {
      case "save": {
        const name = safeName(params.name);
        if (typeof params.content !== "string") throw new Error("content must be text");
        const content = Buffer.from(params.content, "utf8");
        const config = await nelvi.config();
        const max = config["max-note-bytes"];
        if (!Number.isSafeInteger(max) || max < 1 || content.length > Math.min(max, 32768)) throw new Error("note exceeds configured size limit");
        const sha256 = createHash("sha256").update(content).digest("hex");
        await nelvi.uploadFile(filePath(name), content, content.length, {sha256, overwrite:true});
        await nelvi.publishEvent("org.example.documents.saved", {name, sha256});
        return {name, size:content.length, sha256};
      }
      case "read": {
        const name = safeName(params.name);
        const chunks = [];
        let size = 0;
        const destination = new Writable({write(chunk, _encoding, done) {
          size += chunk.length;
          if (size > 32768) return done(new Error("note exceeds download limit"));
          chunks.push(Buffer.from(chunk)); done();
        }});
        await nelvi.downloadFile({path:filePath(name)}, destination);
        return {name, content:Buffer.concat(chunks).toString("utf8")};
      }
      case "versions": {
        const name = safeName(params.name);
        return nelvi.listFileVersions({path:filePath(name)});
      }
      default: throw new Error("unknown documents method");
    }
  };
}
