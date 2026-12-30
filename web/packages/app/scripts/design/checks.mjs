import { execFileSync } from "node:child_process";
import process from "node:process";
import { tmpdir } from "node:os";
import { join, dirname } from "node:path";
import { strict as assert } from "node:assert";
import { mkdtempSync, mkdirSync, rmSync, readFileSync, writeFileSync } from "node:fs";
import { test } from "node:test";

import { scan } from "./rules.mjs";
import { scionChanges } from "./incremental.mjs";

const page = "web/packages/app/src/pages/NewPage/Example.tsx";
const css = page.replace(".tsx", ".module.css");
test("static color declarations preserve multiline locations", () => {
  const hits = scan(
    css,
    ".row {color:var(--muted); fill:currentColor; background:url(#fff); border:1px solid transparent;\n/* ignore #fff in comments */\ncolor:#abc;\nbackground:\n rgb(1, 2, 3); }",
  );
  assert.equal(hits.length, 2);
  assert.equal(hits[0].value, "#abc");
  assert.equal(hits[1].line, 4);
  assert.equal(hits[1].end, 5);
  assert.equal(scan(css, ".a{ color:oklch(0.9 0 0);outline-color:hsl(10 20% 30%); }").length, 2);
});
test("distinguishes public imports, private paths, primitives and native controls", () => {
  const code = [
    'import {Button} from "@/components/ui";',
    'import "csgclaw-ui/styles.css";',
    'export * from "csgclaw-ui/src/components/Button";',
    'import("radix-ui");',
    'const ui=<><Button/><button/><button role="switch"/><select/><input type="hidden"/><div style={{backgroundColor:"#def"}}/></>;',
  ].join("\n");
  assert.deepEqual(
    scan(page, code).map((f) => f.rule),
    ["private", "radix", "native", "switch", "native", "color"],
  );
  assert.equal(scan("web/packages/csgclaw-ui/src/Button.tsx", 'import "radix-ui";const x=<button/>;').length, 0);
});
test("standalone style blocks retain document coordinates and ignore scripts", () => {
  const hits = scan(
    "guide.html",
    '<style>\n.a{color:#fff}</style>\n<script>const s="#123"</script>\n<p style="color: #456">x</p>',
  );
  assert.deepEqual(
    hits.map((h) => h.line),
    [2, 4],
  );
});
test("inventory discovers new pages, shared components, empty results and standalone entries", (t) => {
  const root = mkdtempSync(join(tmpdir(), "design-inventory-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  function add(path, source) {
    const name = join(root, "web/packages", path);
    mkdirSync(dirname(name), { recursive: true });
    writeFileSync(name, source);
  }
  add("app/src/pages/FuturePage/FuturePage.tsx", "const item = <button/>");
  add("app/src/pages/FuturePage/file.test.tsx", "const example = <button/>");
  add("app/src/components/business/NewPanel/index.ts", "export {}");
  add("app/public/tutorial/start.html", "<style>p{color:#fff}</style>");
  add("csgclaw-ui/src/theme.css", ":root{--white:#fff}");
  add("csgclaw-ui/src/components/Example/index.ts", "export {}");
  const report = JSON.parse(
    execFileSync(process.execPath, ["scripts/design/check.mjs", "--root", root, "--all", "--json"], {
      encoding: "utf8",
    }),
  );
  assert.equal(report.files.length, 5);
  assert.equal(report.groups.FuturePage.rules.native, 1);
  assert.equal(report.groups["public/tutorial/start.html"].rules.color, 1);
  assert.deepEqual(report.files.find((f) => f.component === "NewPanel").rules, {});
  assert.equal(report.files.find((f) => f.component === "Example").manual, "unverified");
  assert.equal(report.files.find((f) => f.file.endsWith("theme.css")).scope, "theme");
  assert.equal(report.totals.review, 2);
  assert.equal(
    readFileSync(join(root, "web/packages/app/src/pages/FuturePage/FuturePage.tsx"), "utf8"),
    "const item = <button/>",
  );
  for (const item of report.findings) {
    for (const key of ["file", "line", "end", "rule", "value", "suggestion", "example", "guide"])
      assert.ok(item[key], key);
  }
});

test("navigation, radio groups and special inputs keep their native semantics", () => {
  const source = `<nav><a href="/home">Home</a><button aria-current={active}>Section</button>
 <input type={"file"}/><input type="radio"/><input type="date"/><input type="range"/><input type={type}/>
 <Switch role="switch"/><input type="checkbox"/></nav>`;
  const hits = scan(page, source);
  assert.equal(hits.length, 2);
  assert.match(hits[0].suggestion, /aria-current/);
  assert.match(hits[1].example, /Checkbox/);
});
test("literal imports, re-exports and private CSS are classified without reacting to comments", () => {
  assert.deepEqual(scan(page, '// import "radix-ui"\nimport "@/components/ui"; import "csgclaw-ui";'), []);
  const hits = scan(page, 'import("@radix-ui/react-dialog");require("../../csgclaw-ui/src/Button");');
  assert.deepEqual(
    hits.map((h) => h.rule),
    ["radix", "private"],
  );
  assert.equal(
    scan(css, '@import "csgclaw-ui/styles.css"; @import url("csgclaw-ui/src/Private.css");')[0].value,
    "csgclaw-ui/src/Private.css",
  );
});
test("theme suggestions use the owning scope and ignore URL fragments and system colors", () => {
  const style =
    '.a {background:url("icon.svg#def");color:var(--text);fill:currentColor; border-color:transparent;box-shadow:0 0 1px #111;}';
  const hits = scan("web/packages/csgclaw-ui/src/components/A/A.module.css", style);
  assert.equal(hits.length, 1);
  assert.equal(hits[0].example, "var(--csgclaw-ui-shadow-sm)");
  assert.equal(scan(css, style)[0].example, "var(--shadow-sm)");
  const html = scan("guide.html", "<style>:root{--ink:#000}p{color:#333}</style>");
  assert.equal(html.length, 1);
  assert.equal(html[0].example, "var(--ink)");
});
test("a syntax failure cannot look like a clean scan", () => {
  assert.throws(() => scan(css, ".x { color:#123"));
  assert.throws(() => scan(page, "const broken=<div>"), /Unable to parse/);
});

test("secondary information uses the appropriate token namespace", () => {
  const sample = ".count {color: #667085}";
  assert.match(scan(css, sample)[0].suggestion, /var\(--muted\)/);
  assert.match(
    scan("web/packages/csgclaw-ui/src/components/X/X.module.css", sample)[0].suggestion,
    /var\(--csgclaw-ui-muted\)/,
  );
});

test("reports literal type and physical or logical corner sizes once per declaration", () => {
  const hits = scan(
    css,
    ".row {\n font-size:\n  13px;\n border-radius: 0 var(--radius-md)\n  2.5px 0 / 50%;\n border-top-right-radius:50%;border-start-end-radius:1rem;}",
  );
  assert.deepEqual(
    hits.map(({ rule, line, end, value }) => [rule, line, end, value]),
    [
      ["font-size", 2, 3, "13px"],
      ["radius", 4, 5, "2.5px"],
      ["radius", 6, 6, "50%"],
      ["radius", 6, 6, "1rem"],
    ],
  );
  assert.equal(hits[2].example, "var(--radius-full)");
});

test("leaves tokens, zero, inheritance, relative percentages and calculated geometry alone", () => {
  assert.deepEqual(
    scan(
      css,
      `:root{--radius:8px;--type-body:13px}
    p{font-size:var(--type-body, 13px);font-size:100%;font-size:inherit;
      border-radius: 0 0px 0% 0; border-radius:calc(100% - 1px);border-radius:var(--radius) /* 4px */}`,
    ),
    [],
  );
  assert.deepEqual(scan(page, "const x=<p style={{fontSize:width, borderRadius:0}}/>"), []);
});

test("handles multiline JSX, shared theme references and standalone styles", () => {
  const code = 'const view=<div style={{fontSize:\n  14, borderBottomLeftRadius:"6px", "border-radius":\n`6px\n 0`}}/>';
  const hits = scan("web/packages/csgclaw-ui/src/components/A/A.tsx", code);
  assert.deepEqual(
    hits.map((h) => [h.rule, h.line, h.end]),
    [
      ["font-size", 1, 2],
      ["radius", 2, 2],
      ["radius", 2, 4],
    ],
  );
  assert.equal(hits[0].example, "var(--csgclaw-ui-type-body)");
  assert.equal(hits[1].example, "var(--csgclaw-ui-radius-md)");
  const html = scan(
    "guide.html",
    '<style>:root{--size:12px}\np{font-size:13px}</style>\n<p style="border-radius:4px"></p>',
  );
  assert.deepEqual(
    html.map((h) => [h.rule, h.line]),
    [
      ["font-size", 2],
      ["radius", 3],
    ],
  );
});

function reviewWorkspace(t) {
  const root = mkdtempSync(join(tmpdir(), "design-review-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const env = { ...process.env, GIT_CONFIG_NOSYSTEM: "1", GIT_CONFIG_GLOBAL: join(root, "empty-config") };
  for (const key of ["GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY"])
    delete env[key];
  const git = (...args) =>
    execFileSync(
      "git",
      ["-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgSign=false", ...args],
      { cwd: root, env, encoding: "utf8" },
    ).trim();
  function write(file, source) {
    mkdirSync(dirname(join(root, file)), { recursive: true });
    writeFileSync(join(root, file), source);
  }
  git("init", "-q", "-b", "main");
  write(css, ".row { color: #123; }");
  write(page, "const View = () => <button/>;");
  write("web/packages/app/public/index.html", "<p></p>");
  write("web/packages/app/public/old.html", "<p></p>");
  write("web/packages/csgclaw-ui/src/theme.css", ":root { --text: #333; }");
  git("add", ".");
  git("commit", "-qm", "base");
  git("switch", "-qc", "feature");
  const report = (...args) =>
    JSON.parse(
      execFileSync(process.execPath, ["scripts/design/check.mjs", "--root", root, "--json", "--base", ...args], {
        encoding: "utf8",
        stdio: "pipe",
        env,
      }),
    );
  return { git, write, report };
}

test("incremental review counts moved and repeated matches across committed, staged and local files", (t) => {
  const { git, write, report } = reviewWorkspace(t);
  assert.deepEqual(report("main").files, []);
  write(css, "\n.row { color: #123; }\n.row { color: #123; }");
  git("commit", "-qam", "repeat");
  write(page, "\nconst View = () => <button/>;");
  git("add", page);
  write("web/packages/app/src/new file.css", ".new { font-size: 19px }");
  write("web/packages/csgclaw-ui/src/theme.css", ":root { --text: #999; }");
  git("rm", "-q", "web/packages/app/public/old.html");
  const result = report("main");
  assert.equal(result.mode, "incremental");
  assert.equal(result.base, git("rev-parse", "main"));
  assert.equal(result.files.length, 4);
  assert.equal(result.files.find((f) => f.scope === "theme").manual, "unverified");
  assert.deepEqual(
    result.findings.map((f) => [f.rule, f.line]),
    [
      ["font-size", 1],
      ["color", 3],
    ],
  );
});

test("changing selector, JSX owner or literal is reviewable even with equal totals", (t) => {
  const { write, report } = reviewWorkspace(t);
  write(css, ".other { color: #123; }");
  write(page, "const Dialog = () => <button/>;");
  assert.deepEqual(
    report("main").findings.map((f) => f.rule),
    ["color", "native"],
  );
  write(css, ".row { color: #456; }");
  assert.equal(report("main").findings[0].value, "#456");
});

test("unresolved targets and contradictory modes cannot report a clean incremental scan", (t) => {
  const { report } = reviewWorkspace(t);
  for (const args of [["missing"], ["main", "--all"]]) {
    assert.throws(
      () => report(...args),
      (error) => error.status === 2 && error.stderr.includes("Design check incomplete"),
    );
  }
});

test("local variables with the same name in different components cannot cancel a new control", (t) => {
  const { git, write, report } = reviewWorkspace(t);
  const view = (login, help) =>
    [
      `function Login() { const action = <${login}/>; return action; }`,
      `const Help = () => { const action = <${help}/>; return action; };`,
    ].join("\n");
  write(page, view("button", "Button"));
  git("commit", "-qam", "two components");
  write(page, view("Button", "button"));
  const { findings } = report("HEAD");
  assert.deepEqual(
    findings.map(({ rule, line }) => [rule, line]),
    [["native", 2]],
  );
});

test("mixed CRLF and LF in selectors do not change the identity of an existing color", (t) => {
  const { git, write, report } = reviewWorkspace(t);
  const before = ".row,\n.label {\n  color: #123;\n}\n";
  write(css, before);
  git("commit", "-qam", "multiline selector");
  write(css, before.replaceAll("\n", "\r\n") + ".other { color: var(--text); }\n.next { color: #456; }");
  assert.deepEqual(
    report("HEAD").findings.map(({ value, line }) => [value, line]),
    [["#456", 6]],
  );
});

test("Scion combines committed and local edits by final file ID and mode", () => {
  const entry = (path, old_id, new_id, new_mode = "file") => ({
    path,
    old_id,
    new_id,
    old_mode: old_id ? "file" : null,
    new_mode: new_id ? new_mode : null,
    status: !old_id ? "A" : !new_id ? "D" : "M",
  });
  const changed = scionChanges(
    [entry("restored", "a", "b"), entry("mode", "a", "b"), entry("removed", "a", null), entry("new", null, "b")],
    [
      entry("restored", "b", "a"),
      entry("mode", "b", "a", "executable"),
      entry("removed", null, "c"),
      entry("new", "b", "c"),
      entry("local", null, "d"),
    ],
  );
  assert.deepEqual(
    changed,
    new Map([
      ["mode", true],
      ["removed", true],
      ["new", false],
      ["local", false],
    ]),
  );
});

test("Git skips ignored files after untracking and compares non-ignored copies against their base", (t) => {
  const { git, write, report } = reviewWorkspace(t);
  git("rm", "--cached", css);
  write(".gitignore", "/" + css + "\n");
  git("add", ".gitignore");
  git("commit", "-qm", "stop tracking styles");
  write(css, ".broken {");
  assert.deepEqual(report("main").files, []);
  write(".gitignore", "");
  write(css, ".row { color: #123; }\n.new { color: #456; }");
  assert.deepEqual(
    report("main").findings.map((f) => f.value),
    ["#456"],
  );
});
