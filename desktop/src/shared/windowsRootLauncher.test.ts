import assert from "node:assert/strict";
import test from "node:test";
import {
  WINDOWS_ROOT_LAUNCHER_MARKER,
  WINDOWS_ROOT_LAUNCHER_MARKER_PREFIX,
  windowsRootLauncherMarkerVersion,
} from "./windowsRootLauncher";

test("reads the root launcher marker version from binary bytes", () => {
  assert.equal(
    windowsRootLauncherMarkerVersion(
      Buffer.from(`prefix ${WINDOWS_ROOT_LAUNCHER_MARKER} suffix`),
    ),
    1,
  );
  assert.equal(
    windowsRootLauncherMarkerVersion(
      Buffer.from(`${WINDOWS_ROOT_LAUNCHER_MARKER_PREFIX}12`),
    ),
    12,
  );
  assert.equal(
    windowsRootLauncherMarkerVersion(Buffer.from("stock squirrel stub")),
    undefined,
  );
  assert.equal(
    windowsRootLauncherMarkerVersion(
      Buffer.from(`${WINDOWS_ROOT_LAUNCHER_MARKER_PREFIX}unknown`),
    ),
    undefined,
  );
});
