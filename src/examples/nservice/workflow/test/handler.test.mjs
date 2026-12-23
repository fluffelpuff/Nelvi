import {test} from "node:test";
import assert from "node:assert/strict";
import {createHandler} from "../handler.mjs";

test("workflow calls existing Core-mediated RPC, publishes event and notification", async()=>{
 const calls=[];
 const h=createHandler({config:async()=>({"workflow-name":"example"}),invokeService:async(service,method,params)=>{calls.push([service,method,params]);return service.endsWith("profile")?{label:"Tenant"}:{sha256:"abc"};},publishEvent:async(...a)=>calls.push(["event",...a]),createNotification:async(...a)=>calls.push(["notification",...a])});
 const result=await h({method:"run",params:{name:"n1",content:"hi"}});
 assert.equal(result.document.sha256,"abc");
 assert.deepEqual(calls[0],["org.example.profile","describe",{}]);
 assert.deepEqual(calls[1],["org.example.documents","save",{name:"n1",content:"hi"}]);
 assert.equal(calls[2][1],"org.example.workflow.completed");
 assert.equal(calls[3][0],"notification");
 await assert.rejects(h({method:"run",params:{name:"../oops",content:"x"}}),/invalid note/);
});
test("worker is queued through the existing Core worker bridge", async()=>{
 const h=createHandler({startWorker:async(id,input)=>({id,input})});
 assert.deepEqual(await h({method:"queue-receipt",params:{reference:"r_1"}}),{id:"receipt",input:{reference:"r_1"}});
 await assert.rejects(h({method:"queue-receipt",params:{reference:"../../"}}),/invalid reference/);
});
