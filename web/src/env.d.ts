// jq79 single-file components, imported as modules through the jq79/vite plugin.
declare module "*.html" {
  import type { Component79 } from "jq79";
  const component: Component79;
  export default component;
}

// Vite asset URLs (the elkjs worker script).
declare module "*?url" {
  const url: string;
  export default url;
}
