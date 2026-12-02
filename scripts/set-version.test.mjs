import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { afterEach, beforeEach, describe, it } from "node:test";
import assert from "node:assert/strict";
import {
  parseVersion,
  prepareUpdates,
  runCli,
  updateGoAppVersion,
  updateJsonVersion,
  validateBrowserVersion,
} from "./set-version.mjs";

let root;

function writeFixture(rel, content) {
  const fullPath = join(root, rel);
  mkdirSync(dirname(fullPath), { recursive: true });
  writeFileSync(fullPath, content, "utf8");
}

function seedWorkspace({ appVersion = "1.0.0-alpha4", browserVersion = "0.3.0" } = {}) {
  writeFixture(
    "frontend/package.json",
    JSON.stringify({ name: "rename-studio-frontend", private: true, version: appVersion }, null, 2) + "\n",
  );
  writeFixture(
    "frontend/package-lock.json",
    JSON.stringify(
      {
        name: "rename-studio-frontend",
        version: appVersion,
        lockfileVersion: 3,
        packages: { "": { name: "rename-studio-frontend", version: appVersion } },
      },
      null,
      2,
    ) + "\n",
  );
  writeFixture(
    "backend/internal/app/app.go",
    [
      "package app",
      "",
      "var (",
      `\tVersion   = ${JSON.stringify(appVersion)}`,
      '\tBuiltAt   = "unknown"',
      ")",
      "",
    ].join("\n"),
  );
  writeFixture(
    "extensions/browser/manifest.json",
    JSON.stringify({ manifest_version: 3, name: "Test", version: browserVersion }, null, 2) + "\n",
  );
  writeFixture(
    "extensions/browser/package.json",
    JSON.stringify({ name: "rename-studio-browser", version: browserVersion }, null, 2) + "\n",
  );
  writeFixture(
    "extensions/browser/package-lock.json",
    JSON.stringify(
      {
        name: "rename-studio-browser",
        version: browserVersion,
        lockfileVersion: 3,
        packages: { "": { name: "rename-studio-browser", version: browserVersion } },
      },
      null,
      2,
    ) + "\n",
  );
}

beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), "rename-studio-version-"));
});

afterEach(() => {
  rmSync(root, { recursive: true, force: true });
});

describe("parseVersion and validateBrowserVersion", () => {
  it("normalizes optional v prefix and accepts semver prereleases", () => {
    assert.equal(parseVersion("v1.0.0"), "1.0.0");
    assert.equal(parseVersion("1.2.3-alpha4"), "1.2.3-alpha4");
    assert.equal(parseVersion("v2.0.0-rc1"), "2.0.0-rc1");
  });

  it("rejects malformed versions", () => {
    for (const bad of ["", "01.0.0", "1.0", "1.0.0-dev1", "1.0.0+build1"]) {
      assert.throws(() => parseVersion(bad));
    }
  });

  it("enforces Chrome extension X.Y.Z constraints", () => {
    assert.doesNotThrow(() => validateBrowserVersion("0.3.0"));
    assert.doesNotThrow(() => validateBrowserVersion("65535.0.1"));
    assert.throws(() => validateBrowserVersion("0.3.0-alpha1"));
    assert.throws(() => validateBrowserVersion("0.0.0"));
    assert.throws(() => validateBrowserVersion("65536.0.0"));
  });
});

describe("update helpers", () => {
  it("preserves property order, lockfile dependencies, and CRLF line endings", () => {
    const source = [
      "{",
      '  "name": "demo",',
      '  "version": "0.3.0",',
      '  "packages": {',
      '    "": { "name": "demo", "version": "0.3.0" },',
      '    "node_modules/vite": { "version": "8.3.5" }',
      "  }",
      "}",
      "",
    ].join("\r\n");

    const updated = updateJsonVersion(source, "0.4.0", { lockfile: true });
    assert.ok(updated.includes("\r\n"));
    const parsed = JSON.parse(updated);
    assert.deepEqual(Object.keys(parsed), ["name", "version", "packages"]);
    assert.equal(parsed.version, "0.4.0");
    assert.equal(parsed.packages[""].version, "0.4.0");
    assert.equal(parsed.packages["node_modules/vite"].version, "8.3.5");
  });

  it("updates only the Version assignment in app.go and preserves alignment", () => {
    const source = 'var (\r\n\tVersion   = "1.0.0-alpha4"\r\n\tBuiltAt   = "unknown"\r\n)\r\n';
    const updated = updateGoAppVersion(source, "1.0.0-beta1");
    assert.equal(updated, 'var (\r\n\tVersion   = "1.0.0-beta1"\r\n\tBuiltAt   = "unknown"\r\n)\r\n');
    assert.equal(updateGoAppVersion(updated, "1.0.0-beta1"), updated);
    assert.throws(() => updateGoAppVersion("package app\n", "1.0.0"));
  });
});

describe("CLI modes", () => {
  it("checks, dry-runs, and updates app and browser targets independently", () => {
    seedWorkspace({ appVersion: "1.0.0-alpha4", browserVersion: "0.3.0" });
    const logs = [];
    const errors = [];
    const io = { log: (msg) => logs.push(msg), error: (msg) => errors.push(msg) };

    assert.equal(runCli(["1.0.0-alpha4", "--check"], root, io), 0);
    assert.equal(runCli(["1.0.0", "--check"], root, io), 1);

    assert.equal(runCli(["0.3.1", "--target", "browser", "--dry-run"], root, io), 0);
    assert.equal(JSON.parse(readFileSync(join(root, "extensions/browser/manifest.json"), "utf8")).version, "0.3.0");

    assert.equal(runCli(["0.3.1", "--target", "browser"], root, io), 0);
    assert.equal(JSON.parse(readFileSync(join(root, "extensions/browser/manifest.json"), "utf8")).version, "0.3.1");
    assert.equal(JSON.parse(readFileSync(join(root, "extensions/browser/package.json"), "utf8")).version, "0.3.1");
    assert.equal(JSON.parse(readFileSync(join(root, "extensions/browser/package-lock.json"), "utf8")).packages[""].version, "0.3.1");
    assert.equal(JSON.parse(readFileSync(join(root, "frontend/package.json"), "utf8")).version, "1.0.0-alpha4");

    assert.equal(runCli(["1.0.0", "--target", "app"], root, io), 0);
    assert.equal(JSON.parse(readFileSync(join(root, "frontend/package.json"), "utf8")).version, "1.0.0");
    assert.match(readFileSync(join(root, "backend/internal/app/app.go"), "utf8"), /Version\s+=\s+"1\.0\.0"/);
    assert.equal(prepareUpdates(root, "1.0.0", "app").size, 0);
    assert.deepEqual(errors, []);
  });
});
