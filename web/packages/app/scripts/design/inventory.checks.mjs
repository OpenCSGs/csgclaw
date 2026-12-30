import { test } from "node:test";
import { strict as assert } from "node:assert";
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { inventory, summarizeInventory } from "./inventory.mjs";

test("discovers pages, shared components and standalone entries without a manifest", (t) => {
  const root = mkdtempSync(join(tmpdir(), "design-inventory-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  for (const file of [
    "app/src/pages/NewPage/View.tsx",
    "app/src/pages/NewPage/components/Row.tsx",
    "app/src/pages/index.ts",
    "app/src/routes/AppRouter.tsx",
    "app/src/components/business/Shared/View.tsx",
    "app/public/demo/index.html",
    "app/index.html",
    "csgclaw-ui/src/components/Foo/index.ts",
    "app/src/pages/NewPage/View.test.tsx",
    "app/src/types.d.ts",
    "app/src/__fixtures__/mock.js",
    "app/src/shared/styles/tokens.css",
    "csgclaw-ui/src/theme.css",
    "app/src/bootstrap/UiLab/Demo.tsx",
  ]) {
    const path = join(root, "web/packages", file);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, "");
  }
  const files = inventory(root);
  assert.equal(files.length, 11);
  assert.deepEqual(summarizeInventory(files), {
    pages: ["NewPage"],
    entries: ["web/packages/app/index.html", "web/packages/app/public/demo/index.html"],
  });
  assert.equal(files.filter((x) => x.scope === "theme").length, 2);
  assert.equal(files.filter((x) => x.scope === "lab").length, 1);
  assert.equal(files.filter((x) => x.file.endsWith(".html")).length, 2);
  assert.deepEqual(
    files.filter((x) => x.component).map((x) => x.component),
    ["Shared", "Foo"],
  );
  assert.ok(files.some((x) => x.owner === "NewPage"));
  assert.ok(files.every((x) => x.manual === "unverified"));
});
