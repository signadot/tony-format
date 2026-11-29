// Builds tony.wasm from go-tony/wasm and copies beside it the wasm_exec.js of the Go that
// built it, which the module needs and which changes from one Go release to the next.
//
//     node build.mjs
//
// It prints the module's size, raw and gzipped (zlib, level 9), since size is what a page
// loading it pays.

import { execFileSync } from "node:child_process";
import { readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const here = dirname(fileURLToPath(import.meta.url));
const goTony = join(here, "..", "go-tony");
const out = join(here, "tony.wasm");

execFileSync("go", ["build", "-trimpath", "-ldflags=-s -w", "-o", out, "./wasm"], {
  cwd: goTony,
  env: { ...process.env, GOOS: "js", GOARCH: "wasm" },
  stdio: "inherit",
});

const goroot = execFileSync("go", ["env", "GOROOT"], { cwd: goTony, encoding: "utf8" }).trim();
// Written rather than copied: a copy keeps the module cache's read-only mode, and the next
// build could not replace it.
const execJS = join(here, "wasm_exec.js");
rmSync(execJS, { force: true });
writeFileSync(execJS, readFileSync(join(goroot, "lib", "wasm", "wasm_exec.js")));

const raw = statSync(out).size;
const gz = gzipSync(readFileSync(out), { level: 9 }).length;
const mb = (n) => (n / 1e6).toFixed(2) + " MB";
console.log(`tony.wasm: ${mb(raw)} raw, ${mb(gz)} gzipped`);
