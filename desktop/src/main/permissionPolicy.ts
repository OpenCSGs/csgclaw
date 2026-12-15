import type { MediaAccessPermissionRequest, Session } from "electron";

const allowedPermissions = new Set(["notifications", "clipboard-sanitized-write", "fullscreen"]);

export function installPermissionPolicy(session: Session, allowedOrigin: string): void {
  session.setPermissionRequestHandler((webContents, permission, callback, details) => {
    const origin = safeOrigin(details.requestingUrl || webContents.getURL());
    if (permission === "media") {
      const { isMainFrame, mediaTypes } = details as MediaAccessPermissionRequest;
      callback(origin === allowedOrigin && isMainFrame && mediaTypes?.length === 1 && mediaTypes[0] === "audio");
      return;
    }
    callback(origin === allowedOrigin && allowedPermissions.has(permission));
  });
  session.setPermissionCheckHandler((_webContents, permission, requestingOrigin, details) => {
    const origin = safeOrigin(requestingOrigin);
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
