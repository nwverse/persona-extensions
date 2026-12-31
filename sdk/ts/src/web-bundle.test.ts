import { afterEach, expect, test } from "bun:test";
import { linkSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { buildWebBundle } from "@persona/extension/web-bundle";
import { WEB_BUNDLE_FILES_MOST, WEB_BUNDLE_PAGE_BYTES_MOST } from "./wire.ts";

const page = { tier: "static", entry: "index.html" } as const;
const roots: string[] = [];
function output() {
  const root = mkdtempSync(join(tmpdir(), "persona-web-build-"));
  roots.push(root);
  return root;
}
afterEach(() => {
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});

test("a split browser build produces sorted manifest records for the original bytes", async () => {
  const source = output();
  const root = output();
  const assets = join(root, "assets");
  writeFileSync(join(source, "index.js"), `import('./chart.js').then(chart => document.title = chart.title)`);
  writeFileSync(join(source, "chart.js"), `export const title = "${"x".repeat(300_000)}"`);
  const result = await Bun.build({ entrypoints: [join(source, "index.js")], outdir: assets, target: "browser", splitting: true, minify: true });
  expect(result.success).toBe(true);
  expect(result.outputs.some(file => file.kind === "chunk")).toBe(true);
  writeFileSync(join(root, page.entry), `<script type="module" src="./assets/index.js"></script>`);
  writeFileSync(join(assets, "data.json"), `{"title":"☀"}`);
  writeFileSync(join(assets, "ui.woff2"), Uint8Array.of(119, 79, 70, 50, 0, 255));
  const bundle = buildWebBundle(root, page);
  const paths = bundle.files.map(file => file.path);
  expect(paths).toEqual([...paths].sort());
  expect(paths).toHaveLength(result.outputs.length + 3);
  expect(bundle.files.some(file => file.bytes > 256 * 1024)).toBe(true);
  for (const file of bundle.files) {
    const bytes = readFileSync(join(root, file.path));
    expect(file.bytes).toBe(bytes.length);
    expect(file.sha256).toBe(new Bun.CryptoHasher("sha256").update(bytes).digest("hex"));
  }
  expect(buildWebBundle(root, page)).toEqual(bundle);
});

test("the build adapter never follows links or invents an entry", () => {
  const root = output();
  expect(() => buildWebBundle(root, page)).toThrow("Missing");
  writeFileSync(join(root, page.entry), "<main/>");
  expect(() => buildWebBundle(root, { ...page, entry: "../index.html" })).toThrow();
  symlinkSync(output(), join(root, "assets"), "junction");
  expect(() => buildWebBundle(root, page)).toThrow("regular file");
});

test("the build adapter rejects unsupported output and enforces generated page and file limits", () => {
  const root = output();
  const assets = join(root, "assets");
  mkdirSync(assets);
  writeFileSync(join(root, page.entry), " ");
  const binary = join(assets, "app.wasm");
  writeFileSync(binary, "\x00asm");
  expect(() => buildWebBundle(root, page)).toThrow("Unsupported");
  rmSync(binary);
  writeFileSync(join(assets, "app.js"), Buffer.alloc(WEB_BUNDLE_PAGE_BYTES_MOST));
  expect(() => buildWebBundle(root, page)).toThrow("byte limit");
  rmSync(join(assets, "app.js"));
  for (let index = 0; index < WEB_BUNDLE_FILES_MOST; index++) writeFileSync(join(assets, `${index}.js`), "");
  expect(() => buildWebBundle(root, page)).toThrow("Too many");
});

test("the build adapter rejects hardlinks, FIFOs, excessive nesting depth and excessive empty directories", () => {
  const linkedRoot = output();
  const outside = output();
  writeFileSync(join(linkedRoot, page.entry), "<main/>");
  writeFileSync(join(outside, "shared.js"), "export const v = 1;");
  linkSync(join(outside, "shared.js"), join(linkedRoot, "shared.js"));
  expect(() => buildWebBundle(linkedRoot, page)).toThrow("regular file");

  if (process.platform !== "win32") {
    const fifoRoot = output();
    writeFileSync(join(fifoRoot, page.entry), "<main/>");
    const mk = spawnSync("mkfifo", [join(fifoRoot, "pipe.js")], { timeout: 2000 });
    expect(mk.status).toBe(0);
    expect(() => buildWebBundle(fifoRoot, page)).toThrow("regular file");
  }

  const deepRoot = output();
  writeFileSync(join(deepRoot, page.entry), "<main/>");
  let current = deepRoot;
  for (let i = 0; i < 70; i++) {
    current = join(current, `d${i}`);
    mkdirSync(current);
  }
  expect(() => buildWebBundle(deepRoot, page)).toThrow("nesting");

  const wideRoot = output();
  writeFileSync(join(wideRoot, page.entry), "<main/>");
  for (let i = 0; i < 1030; i++) mkdirSync(join(wideRoot, `dir${i}`));
  expect(() => buildWebBundle(wideRoot, page)).toThrow("directories");

  // Symlinked root directory is rejected; zero-byte assets remain valid.
  const targetRoot = output();
  writeFileSync(join(targetRoot, page.entry), "<main/>");
  writeFileSync(join(targetRoot, "empty.js"), "");
  const bundleWithEmpty = buildWebBundle(targetRoot, page);
  expect(bundleWithEmpty.files.find(file => file.path === "empty.js")?.bytes).toBe(0);
  const linkParent = output();
  const rootLink = join(linkParent, "linked-root");
  symlinkSync(targetRoot, rootLink, "dir");
  expect(() => buildWebBundle(rootLink, page)).toThrow("output directory");
});

