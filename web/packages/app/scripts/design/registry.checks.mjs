import { test } from "node:test";
import { strict as assert } from "node:assert";
import { mkdtempSync, rmSync, writeFileSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import ts from "typescript";
import { publicComponents, registry } from "./registry.mjs";

test("follows named aliases and star exports but skips type-only exports and utilities", (t) => {
  const root = mkdtempSync(join(tmpdir(), "registry-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const entry = join(root, "index.ts");
  writeFileSync(
    join(root, "nested.ts"),
    `
 export const NewPanel=()=>({type:"div",key:null,props:{}});
 export const Helper=()=>42;
 export type PanelProps={name:string};
 export const usePanel=NewPanel;
 `,
  );
  writeFileSync(join(root, "barrel.ts"), 'export * from "./nested";');
  writeFileSync(
    entry,
    'export * from "./barrel"; export { NewPanel as Alias } from "./nested"; export type { NewPanel as TypeAlias } from "./nested";',
  );
  const program = ts.createProgram([entry], { strict: true, types: [], noLib: true });
  assert.deepEqual(
    publicComponents(program, entry, root).map((c) => c.name),
    ["Alias", "NewPanel"],
  );
});
test("indexes compound controls and reports undocumented exports", () => {
  const result = registry();
  const names = result.components.map((c) => c.name);
  for (const name of ["DialogRoot", "DialogTitle", "Slider", "TextArea", "DropdownMenuSub"])
    assert.ok(names.includes(name), name);
  assert.ok(!names.includes("GlobalNoticeContext"));
  assert.deepEqual(
    result.missingMetadata,
    result.components.filter((c) => !c.metadata).map((c) => c.name),
  );
  for (const name of ["Slider", "Field", "TextInput", "TextArea", "Switch", "Button"]) {
    assert.ok(result.components.find((item) => item.name === name)?.metadata?.example, name);
  }
  assert.ok(result.version && result.entry);
});
function overrideSlider(fields) {
  return (path) => {
    const data = JSON.parse(readFileSync(path, "utf8"));
    if (data.Slider) Object.assign(data.Slider, fields);
    return data;
  };
}
test("rejects a removed theme token", () => {
  assert.throws(() => registry(overrideSlider({ tokens: ["--csgclaw-ui-does-not-exist"] })), /unknown theme token/);
});
test("type-checks example props without executing the snippet", () => {
  assert.throws(() => registry(overrideSlider({ example: '<Slider value="bad" />' })), /not assignable/);
});

test("rejects non-library token names in examples", () => {
  assert.throws(() => registry(overrideSlider({ tokens: ["--primary"] })), /Incomplete metadata: Slider/);
});
