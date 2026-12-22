import console from "node:console";
import process from "node:process";
import { URL, fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { scan } from "./rules.mjs";
import { execFileSync } from "node:child_process";

const defaultRoot = fileURLToPath(new URL("../../../../../", import.meta.url));
const app = "web/packages/app/";
const ui = "web/packages/csgclaw-ui/src/";
function filesUnder(root, dir) {
  return readdirSync(join(root, dir), { withFileTypes: true }).flatMap((entry) => {
    const name = dir + entry.name;
    if (entry.isDirectory())
      return ["node_modules", "__tests__", "__fixtures__"].includes(entry.name) ? [] : filesUnder(root, name + "/");
    return entry.isFile() ? [name] : [];
  });
}
function inputFiles(root) {
  const files = [
    ...filesUnder(root, app + "src/"),
    ...filesUnder(root, app + "public/"),
    ...filesUnder(root, ui),
    ...readdirSync(join(root, app))
      .filter((name) => name.endsWith(".html"))
      .map((name) => app + name),
  ];
  return files
    .filter((name) => /\.(?:[jt]sx?|css|html)$/.test(name) && !/\.(?:test|spec)\.[jt]sx?$|\.d\.ts$/.test(name))
    .sort();
}
function group(file) {
  if (file.startsWith(ui)) return "csgclaw-ui";
  if (file.endsWith(".html")) return file.slice(app.length);
  const local = file.slice(app.length);
  return (
    local.match(/^src\/pages\/([^/]+)/)?.[1] ??
    (local.startsWith("src/components/business/")
      ? "business"
      : local.startsWith("src/bootstrap/UiLab/")
        ? "UI Lab"
        : "shared & shell")
  );
}
function main() {
  const { values } = parseArgs({
    options: {
      root: { type: "string" },
      all: { type: "boolean" },
      json: { type: "boolean" },
      summary: { type: "boolean" },
    },
  });
  const root = values.root ? resolve(values.root) : defaultRoot;

  let revision;
  try {
    revision = execFileSync(existsSync(join(root, ".scion/state.json")) ? "scn" : "git", ["rev-parse", "HEAD"], {
      cwd: root,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
    }).trim();
  } catch {
    revision = "unverified";
  }
  const files = [];
  const groups = new Map();
  const findings = [];
  const themeFiles = new Set([app + "src/shared/styles/tokens.css", ui + "theme.css"]);
  for (const file of inputFiles(root)) {
    const owner = group(file);
    if (!groups.has(owner)) groups.set(owner, { files: 0, manual: "unverified", rules: {} });
    const record = groups.get(owner);
    record.files++;
    const scope = themeFiles.has(file) ? "theme" : owner === "UI Lab" ? "lab" : "scanned";
    const component = file.match(
      /^web\/packages\/(?:app\/src\/components\/business|csgclaw-ui\/src\/components)\/([^/]+)\//,
    )?.[1];
    const rules = {};
    files.push({ file, owner, component, scope, rules, manual: "unverified" });
    if (scope !== "scanned") continue;
    for (const item of scan(file, readFileSync(join(root, file), "utf8"))) {
      const level = "review";
      rules[item.rule] = (rules[item.rule] ?? 0) + 1;
      record.rules[item.rule] = (record.rules[item.rule] ?? 0) + 1;
      findings.push({ ...item, level, owner });
    }
  }
  const totals = { review: findings.length };
  const report = {
    revision,
    mode: "inventory",
    groups: Object.fromEntries(groups),
    files,
    totals,
    findings,
  };
  if (values.json) console.log(JSON.stringify(report, null, 2));
  else {
    console.log("Design check |", report.mode, "|", revision);

    console.table([...groups].map(([area, g]) => ({ area, files: g.files, ...g.rules, manual: g.manual })));
    if (!values.summary)
      for (const f of findings)
        console.log(f.file + ":" + f.line, f.level, f.rule, f.value, "—", f.suggestion, f.example, f.guide);
    console.log(totals);
  }
}
try {
  main();
} catch (error) {
  console.error("Design check incomplete:", error.message);
  process.exitCode = 2;
}
