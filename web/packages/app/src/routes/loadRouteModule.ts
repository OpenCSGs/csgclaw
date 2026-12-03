const ROUTE_CHUNK_RETRY_KEY = "csgclaw.route-chunk-retry";

export type RouteChunkRecoveryEnvironment = {
  clearRetryMarker: () => void;
  getRetryMarker: () => string | null;
  reload: () => void;
  setRetryMarker: (marker: string) => void;
};

export function isRouteChunkLoadError(error: unknown): boolean {
  const message = error instanceof Error ? error.message : typeof error === "string" ? error : "";
  return /failed to fetch dynamically imported module|error loading dynamically imported module|importing a module script failed|failed to load module script|unable to preload css/i.test(
    message,
  );
}

export type LoadRouteModuleOptions = {
  environment?: RouteChunkRecoveryEnvironment;
  // Returns false once the UI that requested the module is gone, so a late
  // chunk failure does not reload the page the user has moved on to.
  isActive?: () => boolean;
};

export async function loadRouteModule<T>(
  moduleID: string,
  importer: () => Promise<T>,
  { environment = browserRouteChunkRecoveryEnvironment(moduleID), isActive }: LoadRouteModuleOptions = {},
): Promise<T> {
  try {
    const loaded = await importer();
    try {
      environment.clearRetryMarker();
    } catch {
      // Storage can be unavailable in hardened browser contexts. A successful
      // import should still render normally.
    }
    return loaded;
  } catch (error) {
    if (!isRouteChunkLoadError(error) || isActive?.() === false) {
      throw error;
    }

    const marker = error instanceof Error ? error.message : String(error);
    let previousMarker: string | null;
    try {
      previousMarker = environment.getRetryMarker();
      if (previousMarker !== marker) {
        environment.setRetryMarker(marker);
      }
    } catch {
      throw error;
    }
    if (previousMarker === marker) {
      throw error;
    }

    try {
      environment.reload();
    } catch {
      throw error;
    }
    return new Promise<T>(() => {});
  }
}

function browserRouteChunkRecoveryEnvironment(moduleID: string): RouteChunkRecoveryEnvironment {
  const key = `${ROUTE_CHUNK_RETRY_KEY}.${moduleID}`;
  return {
    clearRetryMarker: () => window.sessionStorage.removeItem(key),
    getRetryMarker: () => window.sessionStorage.getItem(key),
    reload: () => window.location.reload(),
    setRetryMarker: (marker) => window.sessionStorage.setItem(key, marker),
  };
}
