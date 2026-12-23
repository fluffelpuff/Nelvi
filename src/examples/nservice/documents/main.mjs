import { NelviClient, serve } from "./sdk/nelvi.mjs";
import { createHandler } from "./handler.mjs";

const client = new NelviClient();
await serve(createHandler(client));
