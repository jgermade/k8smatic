// Runs ELK in a Web Worker, so laying out a big cluster never blocks the page.
// The worker script is served from our own origin (CSP: script-src 'self').
import ELK from "elkjs/lib/elk-api";
import workerUrl from "elkjs/lib/elk-worker.min.js?url";
import { fromElk, toElk, type Layout, type View } from "./graph";

let elk: InstanceType<typeof ELK> | undefined;

export const layout = async (v: View): Promise<Layout> => {
  elk ??= new ELK({ workerUrl, workerFactory: (url) => new Worker(url ?? workerUrl) });
  return fromElk(v, await elk.layout(toElk(v)));
};
