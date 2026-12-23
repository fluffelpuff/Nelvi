// Service-to-service calls are mediated by Core, never direct container HTTP.
export function createHandler(nelvi) {
  return async ({method, params = {}}) => {
    switch (method) {
      case "run": {
        const name = params.name;
        if (typeof name !== "string" || !/^[a-zA-Z0-9_-]{1,40}$/.test(name)) throw new Error("invalid note name");
        if (typeof params.content !== "string" || Buffer.byteLength(params.content,"utf8") > 4096) throw new Error("content is required and must be at most 4096 bytes");
        const config = await nelvi.config();
        const profile = await nelvi.invokeService("org.example.profile", "describe", {});
        const document = await nelvi.invokeService("org.example.documents", "save", {name,content:params.content});
        await nelvi.publishEvent("org.example.workflow.completed", {name,sha256:document.sha256});
        await nelvi.createNotification("Example workflow completed", `Saved note ${name}`, "info");
        return {workflow:config["workflow-name"], profile, document};
      }
      case "queue-receipt": {
        const reference = params.reference;
        if (typeof reference !== "string" || !/^[a-zA-Z0-9_-]{1,40}$/.test(reference)) throw new Error("invalid reference");
        // The existing NAR worker queue executes the declared PHP worker.
        return nelvi.startWorker("receipt", {reference});
      }
      default: throw new Error("unknown workflow method");
    }
  };
}
