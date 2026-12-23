// All Core access goes through the generated canonical NService SDK.
export function createHandler(nelvi) {
  return async ({ method }) => {
    switch (method) {
      case "describe": {
        const config = await nelvi.config();
        const previous = await nelvi.getData("describeCount");
        const count = Number.isSafeInteger(previous?.value) ? previous.value + 1 : 1;
        await nelvi.setData("describeCount", count);
        return { label: config.label, describeCount: count };
      }
      case "credential-ready": {
        // Never return, print or persist the secret itself.
        const credential = await nelvi.resolveSecret("integration.token");
        return { configured: typeof credential === "string" && credential.length > 0 };
      }
      default:
        throw new Error("unknown profile method");
    }
  };
}
