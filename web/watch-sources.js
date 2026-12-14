// jq79 loads components ($importAll) outside the module graph, so
// `vp build --watch` (make up) would miss edits to them: this plugin watches
// every source file instead. They are listed again on each build, so a new
// file joins after the next rebuild. Plain JS: the project has no Node types.
import { readdirSync } from "node:fs";
import { join, resolve } from "node:path";

export const watchSources = {
  name: "k8smatic-watch-sources",
  buildStart() {
    for (const dir of ["src", "styleguide"]) {
      for (const entry of readdirSync(resolve(dir), { recursive: true, withFileTypes: true })) {
        if (entry.isFile()) this.addWatchFile(join(entry.parentPath, entry.name));
      }
    }
  },
};
