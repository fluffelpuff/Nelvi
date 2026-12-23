import { test } from "node:test";
import assert from "node:assert/strict";
import { createHandler } from "../handler.mjs";
test("profile uses typed config and the service-owned data namespace", async () => {
  let saved = 0;
  const handler = createHandler({ config: async () => ({ label: "Tenant A" }), getData: async () => ({value: saved}), setData: async (key, value) => { assert.equal(key, "describeCount"); saved = value; } });
  assert.deepEqual(await handler({method:"describe"}), {label:"Tenant A",describeCount:1});
  assert.equal((await handler({method:"describe"})).describeCount, 2);
});
test("secret values never appear in API responses", async () => {
  const handler = createHandler({ resolveSecret: async alias => { assert.equal(alias, "integration.token"); return "not-for-api-output"; } });
  assert.deepEqual(await handler({method:"credential-ready"}), {configured:true});
  await assert.rejects(handler({method:"invalid"}), /unknown profile/);
});
