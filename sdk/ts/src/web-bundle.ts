import { createHash } from "node:crypto";
import { closeSync, constants, fstatSync, lstatSync, openSync, readdirSync, readSync } from "node:fs";
import { join, resolve } from "node:path";
import { WEB_BUNDLE_FILES_MOST, WEB_BUNDLE_FILE_BYTES_MOST, WEB_BUNDLE_PAGE_BYTES_MOST, type WebBundle } from "./wire.ts";

const WEB_BUNDLE_DEPTH_MOST = 64;
const WEB_BUNDLE_DIRS_MOST = 1024;

function readBoundedFile(source: string, path: string, remainingBudget: number): Buffer {
  const flags = constants.O_RDONLY | (constants.O_NOFOLLOW ?? 0) | (constants.O_NONBLOCK ?? 0);
  const fd = openSync(source, flags);
  try {
    const stat = fstatSync(fd);
    if (!stat.isFile() || stat.nlink !== 1) throw new Error(`Expected an unlinked regular file: ${path}`);
    if (stat.size > WEB_BUNDLE_FILE_BYTES_MOST || stat.size > remainingBudget) {
      throw new Error(`Web bundle exceeds its byte limit at ${path}`);
    }
    const bytes = Buffer.alloc(stat.size + 1);
    let count = 0;
    while (count < bytes.length) {
      const n = readSync(fd, bytes, count, bytes.length - count, null);
      if (n === 0) break;
      count += n;
    }
    if (count !== stat.size) throw new Error(`Web bundle file changed during build: ${path}`);
    return bytes.subarray(0, count);
  } finally {
    closeSync(fd);
  }
}

export function buildWebBundle(directory: string, page: Omit<WebBundle, "files">): WebBundle {
  const root = resolve(directory);
  if (!lstatSync(root).isDirectory()) throw new Error("Expected a Web bundle output directory");
  const files: WebBundle["files"] = [];
  let total = 0;
  let dirs = 0;
  function visit(prefix: string, depth: number) {
    const names = new Set<string>();
    for (const name of readdirSync(join(root, prefix))) {
      const path = prefix + name;
      if (!/^[A-Za-z0-9_.~-]*[A-Za-z0-9_~-]$/.test(name) || names.has(name.toLowerCase())) {
        throw new Error(`Invalid or aliased Web bundle path: ${path}`);
      }
      names.add(name.toLowerCase());
      const source = join(root, path);
      const stat = lstatSync(source);
      if (stat.isDirectory()) {
        if (depth >= WEB_BUNDLE_DEPTH_MOST) throw new Error(`Web bundle directory nesting limit exceeded at ${path}`);
        if (++dirs > WEB_BUNDLE_DIRS_MOST) throw new Error("Too many Web bundle directories");
        visit(path + "/", depth + 1);
        continue;
      }
      if (!stat.isFile() || stat.nlink !== 1) throw new Error(`Expected an unlinked regular file: ${path}`);
      if (path === page.entry ? !/\.html?$/i.test(path) : !/\.(?:m?js|css|png|jpe?g|webp|gif|avif|svg|woff2?|json)$/i.test(path)) {
        throw new Error(`Unsupported Web bundle file: ${path}`);
      }
      if (files.length >= WEB_BUNDLE_FILES_MOST) throw new Error("Too many Web bundle files");
      const remaining = WEB_BUNDLE_PAGE_BYTES_MOST - total;
      if (stat.size > WEB_BUNDLE_FILE_BYTES_MOST || stat.size > remaining) {
        throw new Error(`Web bundle exceeds its byte limit at ${path}`);
      }
      const bytes = readBoundedFile(source, path, remaining);
      total += bytes.length;
      files.push({ path, bytes: bytes.length, sha256: createHash("sha256").update(bytes).digest("hex") });
    }
  }
  visit("", 0);
  if (!files.some(file => file.path === page.entry)) throw new Error(`Missing Web bundle entry: ${page.entry}`);
  files.sort((left, right) => left.path < right.path ? -1 : left.path > right.path ? 1 : 0);
  return { ...page, files };
}
