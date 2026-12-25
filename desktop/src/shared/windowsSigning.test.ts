import assert from "node:assert/strict";
import test from "node:test";
import {
  assertWindowsSigningSupported,
  signWindowsFiles,
} from "./windowsSigning";

const certificateSigning = {
  certificateFile: "C:\\certificates\\release.pfx",
  certificatePassword: "secret",
};

test("allows unsigned builds on every host and signed builds on Windows", () => {
  assert.doesNotThrow(() =>
    assertWindowsSigningSupported(undefined, "linux"),
  );
  assert.doesNotThrow(() =>
    assertWindowsSigningSupported(undefined, "darwin"),
  );
  assert.doesNotThrow(() =>
    assertWindowsSigningSupported(certificateSigning, "win32"),
  );
});

test("rejects Windows signing on non-Windows hosts before spawning a signing tool", async () => {
  for (const platform of ["linux", "darwin"] as const) {
    assert.throws(
      () => assertWindowsSigningSupported(certificateSigning, platform),
      new RegExp(`Windows code signing is only supported on Windows hosts.*${platform}`),
    );
    await assert.rejects(
      signWindowsFiles(certificateSigning, ["C:\\app\\CSGClaw.exe"], platform),
      new RegExp(`Windows code signing is only supported on Windows hosts.*${platform}`),
    );
  }
});
