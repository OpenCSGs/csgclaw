import { expect, it } from "vitest";
import {
  cloudTaskDirectory,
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
    expect(JSON.parse(localStorage.getItem("csgclaw.taskEntry.driveFolders." + drive.drive_id)!)).toEqual([
      "reports/June",
    ]);
    expect(readCloudTaskDirectories(drive)).toEqual([choice]);
    expect(relativeDriveFolder(mount, choice.directory)).toBe("reports/June");
    expect(relativeDriveFolder(mount, mount)).toBe("");
    expect(relativeDriveFolder(mount, mount + "-other")).toBeUndefined();
  },
);
