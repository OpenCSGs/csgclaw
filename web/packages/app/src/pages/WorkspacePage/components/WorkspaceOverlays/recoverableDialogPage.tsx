import { lazy, Suspense, useLayoutEffect, useState, type ComponentType } from "react";
import { loadRouteModule, type RouteChunkRecoveryEnvironment } from "@/routes/loadRouteModule";

type PageModule = { default: ComponentType };

// Lazily loads a page shown as a workspace dialog. A stale chunk only reloads
// the app while the dialog is still open, and a failed load is retried the
// next time the dialog opens.
export function recoverableDialogPage(
  moduleID: string,
  importer: () => Promise<PageModule>,
  environment?: RouteChunkRecoveryEnvironment,
): ComponentType {
  let openCount = 0;
  let failed = false;
  const createPage = () =>
    lazy(() =>
      loadRouteModule(moduleID, importer, { environment, isActive: () => openCount > 0 }).catch((error: unknown) => {
        failed = true;
        throw error;
      }),
    );
  let Page = createPage();

  return function RecoverableDialogPage() {
    const [CurrentPage] = useState(() => {
      if (failed) {
        failed = false;
        Page = createPage();
      }
      return Page;
    });

    useLayoutEffect(() => {
      openCount += 1;
      return () => {
        openCount -= 1;
      };
    }, []);

    return (
      <Suspense fallback={null}>
        <CurrentPage />
      </Suspense>
    );
  };
}
