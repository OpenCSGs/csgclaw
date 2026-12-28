import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test, { type TestContext } from "node:test";
import {
  prepareSquirrelVendor,
  requiredSquirrelVendorFiles,
} from "./squirrelVendor";
import { WINDOWS_ROOT_LAUNCHER_MARKER } from "./windowsRootLauncher";

function fixture(t: TestContext) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "csgclaw-squirrel-vendor-"));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const source = path.join(root, "source");
  fs.mkdirSync(source, { recursive: true });
  for (const file of requiredSquirrelVendorFiles) {
    fs.writeFileSync(path.join(source, file), `vendor:${file}`);
  }
  const launcherPath = path.join(root, "csgclaw-launcher.exe");
  fs.writeFileSync(
    launcherPath,
    `MZ launcher ${WINDOWS_ROOT_LAUNCHER_MARKER} payload`,
  );
  const destination = path.join(root, "out", "squirrel-vendor");
  return { root, source, launcherPath, destination };
}

test("stages the full vendor directory and replaces only StubExecutable.exe", (t) => {
  const f = fixture(t);
  const result = prepareSquirrelVendor({
    desktopRoot: f.root,
    launcherPath: f.launcherPath,
    destination: f.destination,
    vendorSource: f.source,
  });
  assert.equal(result, f.destination);
  assert.deepEqual(
    fs.readdirSync(f.destination).sort(),
    [...requiredSquirrelVendorFiles].sort(),
  );
  assert.deepEqual(
    fs.readFileSync(path.join(f.destination, "StubExecutable.exe")),
    fs.readFileSync(f.launcherPath),
  );
  assert.equal(
    fs.readFileSync(path.join(f.destination, "Squirrel.exe"), "utf8"),
    "vendor:Squirrel.exe",
  );
});

test("rebuilds a previously staged vendor directory", (t) => {
  const f = fixture(t);
  fs.mkdirSync(f.destination, { recursive: true });
  fs.writeFileSync(path.join(f.destination, "stale.txt"), "stale");
  prepareSquirrelVendor({
    desktopRoot: f.root,
    launcherPath: f.launcherPath,
    destination: f.destination,
    vendorSource: f.source,
  });
  assert.equal(fs.existsSync(path.join(f.destination, "stale.txt")), false);
});

test("fails before copying when the postinstall 7z helpers are missing", (t) => {
  const f = fixture(t);
  fs.rmSync(path.join(f.source, "7z.exe"));
  assert.throws(
    () =>
      prepareSquirrelVendor({
        desktopRoot: f.root,
        launcherPath: f.launcherPath,
        destination: f.destination,
        vendorSource: f.source,
      }),
    /missing 7z\.exe/,
  );
  assert.equal(fs.existsSync(f.destination), false);
});

test("rejects a missing, unmarked or dangerously located launcher", (t) => {
  const f = fixture(t);
  assert.throws(
    () =>
      prepareSquirrelVendor({
        desktopRoot: f.root,
        launcherPath: path.join(f.root, "missing.exe"),
        destination: f.destination,
        vendorSource: f.source,
      }),
    /Windows root launcher is missing/,
  );

  fs.writeFileSync(f.launcherPath, "MZ stock stub");
  assert.throws(
    () =>
      prepareSquirrelVendor({
        desktopRoot: f.root,
        launcherPath: f.launcherPath,
        destination: f.destination,
        vendorSource: f.source,
      }),
    /missing its version marker/,
  );

  fs.writeFileSync(
    f.launcherPath,
    "MZ csgclaw-windows-launcher/vx payload",
  );
  assert.throws(
    () =>
      prepareSquirrelVendor({
        desktopRoot: f.root,
        launcherPath: f.launcherPath,
        destination: f.destination,
        vendorSource: f.source,
      }),
    /missing its version marker/,
  );

  assert.throws(
    () =>
      prepareSquirrelVendor({
        desktopRoot: f.root,
        launcherPath: f.launcherPath,
        destination: f.source,
        vendorSource: f.source,
      }),
    /must differ from its source/,
  );
});
