#!/usr/bin/env node
// AssemblyScript -> WebAssembly compiler CLI for strategy-bot artifacts.
//
// Usage: node compile.mjs <source.ts> <out.wasm>
// Exit code 0 + writes <out.wasm> on success; non-zero + diagnostics on stderr otherwise.

import { copyFileSync, existsSync, mkdirSync, mkdtempSync, rmSync, statSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import process from "node:process";
import { fileURLToPath } from "node:url";
import { main as ascMain, version as ascVersion } from "assemblyscript/asc";

export const COMPILER_VERSION = ascVersion;

export const COMPILE_ARGS = [
  "--optimize",
  "--noAssert",
  "--runtime",
  "stub",
  "--exportRuntime",
  "--noColors",
];

export async function compile(sourcePath, outPath, options = {}) {
  const src = path.resolve(sourcePath);
  const out = path.resolve(outPath);
  if (!existsSync(src) || !statSync(src).isFile()) {
    throw new Error(`source file not found: ${src}`);
  }
  const outDir = path.dirname(out);
  mkdirSync(outDir, { recursive: true });

  // asc expects a .ts entry and appends ".ts" otherwise. Copy to a temp dir
  // with a fixed name so diagnostics and wasm bytes never embed caller paths.
  const buildDir = mkdtempSync(path.join(os.tmpdir(), "strategy-asc-"));
  try {
    const entryPath = path.join(buildDir, "strategy.ts");
    copyFileSync(src, entryPath);
    const stdout = options.stdout ?? process.stdout;
    const stderr = options.stderr ?? process.stderr;
    const args = [
      "strategy.ts",
      "--baseDir",
      buildDir,
      "--outFile",
      out,
      ...COMPILE_ARGS,
    ];
    const result = await ascMain(args, { stdout, stderr });
    if (result.error) {
      const err = new Error(`assemblyscript compile failed: ${result.error.message ?? result.error}`);
      err.cause = result.error;
      throw err;
    }
    if (!existsSync(out)) {
      throw new Error(`assemblyscript compile did not produce output: ${out}`);
    }
    return { outPath: out, compilerVersion: COMPILER_VERSION };
  } finally {
    rmSync(buildDir, { recursive: true, force: true });
  }
}

async function runCLI(argv) {
  if (argv.length !== 2) {
    process.stderr.write("usage: node compile.mjs <source.ts> <out.wasm>\n");
    process.exitCode = 2;
    return;
  }
  try {
    await compile(argv[0], argv[1], {
      stdout: process.stdout,
      stderr: process.stderr,
    });
  } catch (err) {
    if (err && err.message) {
      process.stderr.write(`${err.message}\n`);
    }
    process.exitCode = 1;
  }
}

const isDirectRun =
  process.argv[1] &&
  path.resolve(process.argv[1]) === path.resolve(fileURLToPath(import.meta.url));

if (isDirectRun) {
  await runCLI(process.argv.slice(2));
}
