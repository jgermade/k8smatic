// The E2E code reads a few environment variables; this avoids pulling in
// @types/node just for `process.env`.
declare const process: { env: Record<string, string | undefined> };
