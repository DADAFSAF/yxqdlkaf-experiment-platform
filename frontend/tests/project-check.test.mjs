import assert from "node:assert/strict";
import test from "node:test";
import { readFile } from "node:fs/promises";
import { build } from "vite";

test("production output keeps business routes in separate chunks", async () => {
  const result = await build({ build: { write: false, minify: false }, logLevel: "silent" });
  const output = result.output;
  const entry = output.find(item => item.type === "chunk" && item.isEntry);
  assert.ok(entry);
  const lazyChunks = output.filter(item => item.type === "chunk" && item.isDynamicEntry);
  for (const name of ["FaultExperiments", "LoadTests", "DataSimulation", "TrafficRecording"]) {
    const chunk = lazyChunks.find(item => item.facadeModuleId?.endsWith("/" + name + ".vue"));
    assert.ok(chunk, name);
    assert.ok(entry.dynamicImports.includes(chunk.fileName), name);
    assert.ok(!entry.imports.includes(chunk.fileName), name);
  }
});

test("Vue type checking is exposed as a project command", async () => {
  const manifest = JSON.parse(await readFile(new URL("../package.json", import.meta.url), "utf8"));
  assert.equal(manifest.scripts.typecheck, "vue-tsc --noEmit");
});
