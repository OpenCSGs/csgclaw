import { expect, it } from "vitest";
import {
  cloudTaskDirectory,
  forgetCloudTaskDirectories,
  readCloudTaskDirectories,
  relativeDriveFolder,
  rememberCloudTaskDirectory,
} from "./taskDirectories";

it.each(["/Users/alice/CSGDrive/account", "C:\\Users\\alice\\CSGDrive\\account"])(
  "resolves recent folders using %s",
  (mount) => {
    const drive = { drive_id: mount, mount_point: mount, user_id: "alice", can_open_locally: true };
    const choice = cloudTaskDirectory(drive, "reports/June");
    rememberCloudTaskDirectory(choice);
    expect(JSON.parse(localStorage.getItem("csgclaw.taskEntry.driveFolders." + choice.connection)!)).toEqual([
      "reports/June",
    ]);
    expect(readCloudTaskDirectories(drive)).toEqual([choice]);
    expect(relativeDriveFolder(mount, choice.directory)).toBe("reports/June");
    expect(relativeDriveFolder(mount, mount)).toBe("");
    expect(relativeDriveFolder(mount, mount + "-other")).toBeUndefined();
  },
);

it("keeps recent folders independent for the same drive ID on different sites", () => {
  const drive = { drive_id: "personal-same", user_id: "alice", mount_point: "/mnt/drive", can_open_locally: true };
  const a = { ...drive, site: ["https://one.example", "https://one.example"] as const };
  const b = { ...drive, site: ["https://two.example", "https://two.example"] as const };
  const report = cloudTaskDirectory(a, "reports");
  rememberCloudTaskDirectory(report);
  expect(readCloudTaskDirectories(b)).toEqual([]);
  const other = cloudTaskDirectory(b, "reports");
  rememberCloudTaskDirectory(other);
  forgetCloudTaskDirectories(other.connection, ["reports"]);
  expect(readCloudTaskDirectories(a)).toEqual([report]);
  expect(readCloudTaskDirectories(b)).toEqual([]);
});
