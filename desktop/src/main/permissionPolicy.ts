import type { FilesystemPermissionRequest, MediaAccessPermissionRequest, Session, WebContents } from "electron";

const allowedPermissions = new Set(["notifications", "clipboard-sanitized-write", "fullscreen"]);

export function installPermissionPolicy(session: Session, allowedOrigin: string): void {
  // Electron rechecks the directory handle with no frame after the native picker closes.
  const selectedDirectories = new Map<string, WebContents>();
  const owners = new WeakSet<WebContents>();
  session.setPermissionRequestHandler((webContents, permission, callback, details) => {
    const origin = safeOrigin(details.requestingUrl || webContents.getURL());
    if (permission === "fileSystem") {
      const { fileAccessType, filePath, isDirectory, isMainFrame } = details as FilesystemPermissionRequest;
      if (origin === allowedOrigin && isMainFrame && isDirectory && fileAccessType === "readable" && filePath &&
          safeOrigin(webContents.getURL()) === allowedOrigin) {
        if (!owners.has(webContents)) {
          owners.add(webContents);
          webContents.once("destroyed", () => {
            for (const [directory, owner] of selectedDirectories) {
              if (owner === webContents) selectedDirectories.delete(directory);
            }
          });
        }
        selectedDirectories.set(filePath, webContents);
        callback(true);
      } else {
        callback(false);
      }
      return;
    }
    if (permission === "media") {
      const { isMainFrame, mediaTypes } = details as MediaAccessPermissionRequest;
      callback(origin === allowedOrigin && isMainFrame && mediaTypes?.length === 1 && mediaTypes[0] === "audio");
      return;
    }
    callback(origin === allowedOrigin && allowedPermissions.has(permission));
  });
  session.setPermissionCheckHandler((webContents, permission, requestingOrigin, details) => {
    const origin = safeOrigin(requestingOrigin);
    if (permission === "fileSystem") {
      const owner = details.filePath && selectedDirectories.get(details.filePath);
      return origin === allowedOrigin && details.fileAccessType === "readable" && !!details.isDirectory &&
        !!owner && !owner.isDestroyed() && (!webContents || (webContents === owner && details.isMainFrame)) &&
        safeOrigin(owner.getURL()) === allowedOrigin;
    }
    if (permission === "media") {
      return origin === allowedOrigin && details.isMainFrame && details.mediaType === "audio";
    }
    return origin === allowedOrigin && allowedPermissions.has(permission);
  });
}

function safeOrigin(rawURL: string): string {
  try {
    return new URL(rawURL).origin;
  } catch {
    return "";
  }
}
