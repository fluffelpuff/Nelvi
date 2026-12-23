import {test} from "node:test";
import assert from "node:assert/strict";
import {Readable} from "node:stream";
import {createHash} from "node:crypto";
import {createHandler} from "../handler.mjs";

test("save delegates to ticketed File Service upload and emits namespaced event", async () => {
  const calls = [];
  const h = createHandler({config:async()=>({"max-note-bytes":20}),uploadFile:async(...args)=>{calls.push(args)},publishEvent:async(...args)=>{calls.push(args)}});
  const result=await h({method:"save",params:{name:"note_1",content:"hello"}});
  assert.equal(result.sha256,createHash("sha256").update("hello").digest("hex"));
  assert.equal(calls[0][0],"note-note_1.txt");
  assert.equal(calls[0][2],5);
  assert.deepEqual(calls[1], ["org.example.documents.saved",{name:"note_1",sha256:result.sha256}]);
  await assert.rejects(h({method:"save",params:{name:"../secrets",content:"hi"}}),/name must/);
  await assert.rejects(h({method:"save",params:{name:"x",content:"x".repeat(21)}}),/size limit/);
});
test("read streams via the SDK download helper and rejects path traversal", async () => {
  const h=createHandler({downloadFile:async(selector,out)=>{assert.deepEqual(selector,{path:"note-a.txt"}); await new Promise((resolve,reject)=>{Readable.from([Buffer.from("OK")]).pipe(out).on("finish",resolve).on("error",reject)});}});
  assert.deepEqual(await h({method:"read",params:{name:"a"}}),{name:"a",content:"OK"});
  await assert.rejects(h({method:"read",params:{name:"/etc/passwd"}}), /name must/);
});
