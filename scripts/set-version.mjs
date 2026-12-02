/**
 * Synchronize release versions across workspace files using only Node.js built-ins.
 */

import { readFileSync, writeFileSync } from "node:fs";
import { resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const REPO_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const SEMVER_RE = /^v?((?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-(?:alpha|beta|rc)(?:0|[1-9][0-9]*))?)$/;
const GO_APP_VERSION_RE = /^([ \t]*Version[ \t]*=[ \t]*)"([^"\r\n]*)"([ \t]*(?:\/\/.*)?)$/gm;

export function parseVersion(raw) {
  const match = SEMVER_RE.exec(String(raw).trim());
  if (!match) {
    throw new Error(
      `Invalid version ${JSON.stringify(raw)}: use X.Y.Z or X.Y.Z-alphaN/betaN/rcN (optionally prefixed with v).`,
    );
  }
  return match[1];
}

export function validateBrowserVersion(version) {
  if (version.includes("-")) {
    throw new Error("Browser extension version must use X.Y.Z without a prerelease suffix.");
  }
  const components = version.split(".").map((part) => Number.parseInt(part, 10));
  if (components.some((part) => part > 65535) || components.every((part) => part === 0)) {
    throw new Error("Browser version components must be 0..65535 and must not all be zero.");
  }
}

export function updateJsonVersion(source, version, { lockfile = false } = {}) {
  const document = JSON.parse(source);
  const targets = [document];
  if (lockfile) {
    const rootPkg = document?.packages?.[""];
    if (!rootPkg || typeof rootPkg !== "object") {
      throw new Error('package-lock.json: missing packages[""] entry');
    }
    // Only the root package changes; dependency versions stay locked.
    targets.push(rootPkg);
  }
  if (targets.every((target) => target.version === version)) {
    return source;
  }
  for (const target of targets) {
    target.version = version;
  }
  const newline = source.includes("\r\n") ? "\r\n" : "\n";
  const ending = source.endsWith("\n") ? newline : "";
  return JSON.stringify(document, null, 2).replaceAll("\n", newline) + ending;
}

export function updateGoAppVersion(source, version) {
  const matches = [...source.matchAll(GO_APP_VERSION_RE)];
  if (matches.length !== 1) {
    throw new Error(`backend/internal/app/app.go: expected exactly one Version assignment, found ${matches.length}`);
  }
  if (matches[0][2] === version) {
    return source;
  }
  return source.replace(GO_APP_VERSION_RE, (_full, prefix, _current, suffix) => `${prefix}${JSON.stringify(version)}${suffix}`);
}

export function prepareUpdates(rootDir, version, target = "app") {
  if (target !== "app" && target !== "browser") {
    throw new Error(`Unsupported target ${JSON.stringify(target)}: expected "app" or "browser".`);
  }
  if (target === "browser") {
    validateBrowserVersion(version);
  }

  const specs = target === "browser"
    ? [
        { rel: "extensions/browser/manifest.json", update: (s) => updateJsonVersion(s, version) },
        { rel: "extensions/browser/package.json", update: (s) => updateJsonVersion(s, version) },
        { rel: "extensions/browser/package-lock.json", update: (s) => updateJsonVersion(s, version, { lockfile: true }) },
      ]
    : [
        { rel: "frontend/package.json", update: (s) => updateJsonVersion(s, version) },
        { rel: "frontend/package-lock.json", update: (s) => updateJsonVersion(s, version, { lockfile: true }) },
        { rel: "backend/internal/app/app.go", update: (s) => updateGoAppVersion(s, version) },
      ];

  // Prepare all edits in memory before writing so invalid layout never causes partial updates.
  const updates = new Map();
  for (const { rel, update } of specs) {
    const absPath = resolve(rootDir, rel);
    const source = readFileSync(absPath, "utf8");
    const updated = update(source);
    if (updated !== source) {
      updates.set(rel, { absPath, content: updated });
    }
  }
  return updates;
}

export function parseArgs(argv) {
  let versionArg;
  let target = "app";
  let dryRun = false;
  let check = false;
  let help = false;

  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === "-h" || arg === "--help") {
      help = true;
    } else if (arg === "--dry-run") {
      dryRun = true;
    } else if (arg === "--check") {
      check = true;
    } else if (arg === "--target") {
      i += 1;
      if (i >= argv.length) {
        throw new Error("--target requires a value (app or browser)");
      }
      target = argv[i];
    } else if (arg.startsWith("--target=")) {
      target = arg.slice("--target=".length);
    } else if (arg.startsWith("-")) {
      throw new Error(`Unknown option: ${arg}`);
    } else if (versionArg === undefined) {
      versionArg = arg;
    } else {
      throw new Error(`Unexpected extra argument: ${arg}`);
    }
  }

  if (help) {
    return { help: true };
  }
  if (dryRun && check) {
    throw new Error("--dry-run and --check cannot be used together.");
  }
  if (versionArg === undefined) {
    throw new Error("Missing required <version> argument.");
  }
  if (target !== "app" && target !== "browser") {
    throw new Error(`Invalid --target ${JSON.stringify(target)}: expected "app" or "browser".`);
  }

  return {
    help: false,
    version: parseVersion(versionArg),
    target,
    dryRun,
    check,
  };
}

export function runCli(argv, rootDir = REPO_ROOT, io = { log: console.log, error: console.error }) {
  let parsed;
  try {
    parsed = parseArgs(argv);
  } catch (err) {
    io.error(`Error: ${err.message}`);
    return 2;
  }

  if (parsed.help) {
    io.log("Usage: node scripts/set-version.mjs <version> [--target app|browser] [--dry-run | --check]");
    return 0;
  }

  let updates;
  try {
    updates = prepareUpdates(rootDir, parsed.version, parsed.target);
  } catch (err) {
    io.error(`Version update failed: ${err.message}`);
    return 1;
  }

  io.log(parsed.target === "browser" ? `Browser extension: ${parsed.version}` : `Release: v${parsed.version}`);
  if (updates.size === 0) {
    io.log("All version fields already match.");
    return 0;
  }

  const readOnly = parsed.dryRun || parsed.check;
  const action = readOnly ? "Needs update" : "Updated";
  for (const [rel, { absPath, content }] of updates) {
    if (!readOnly) {
      writeFileSync(absPath, content, "utf8");
    }
    io.log(`${action}: ${rel}`);
  }
  return parsed.check ? 1 : 0;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  process.exitCode = runCli(process.argv.slice(2));
}
