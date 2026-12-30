import console from "node:console";
import process from "node:process";
import { URL, fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { existsSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { inventory, summarizeInventory } from "./inventory.mjs";
import { comparison } from "./incremental.mjs";
import { scan } from "./rules.mjs";
import { execFileSync } from "node:child_process";

const defaultRoot = fileURLToPath(new URL("../../../../../", import.meta.url));
function main() {
  const { values } = parseArgs({
    options: {
      root: { type: "string" },
      base: { type: "string" },
      all: { type: "boolean" },
      json: { type: "boolean" },
      summary: { type: "boolean" },
    },
  });
  const root = values.root ? resolve(values.root) : defaultRoot;

  if (values.all && values.base !== undefined) throw new Error("Choose either --all or --base");
  const delta = values.base === undefined ? null : comparison(root, values.base);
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
  const entries = inventory(root).filter(({ file }) => !delta || delta.includes(file));
  for (const entry of entries) {
    const { file, owner } = entry;
    if (!groups.has(owner)) groups.set(owner, { files: 0, manual: "unverified", rules: {} });
    const record = groups.get(owner);
    record.files++;
    const scope = entry.scope === "source" ? "scanned" : entry.scope;
    const rules = {};
    files.push({ ...entry, scope, rules });
    if (scope !== "scanned") continue;
    const source = readFileSync(join(root, file), "utf8");
    for (const item of delta ? delta.scan(file, source) : scan(file, source)) {
      const level = "review";
      rules[item.rule] = (rules[item.rule] ?? 0) + 1;
      record.rules[item.rule] = (record.rules[item.rule] ?? 0) + 1;
      findings.push({ ...item, level, owner });
    }
  }
  const totals = { review: findings.length };
  const report = {
    revision,
    mode: delta ? "incremental" : "inventory",
    ...(delta && { target: values.base, base: delta.base }),
    ...summarizeInventory(entries),
    groups: Object.fromEntries(groups),
    files,
    totals,
    findings,
  };
  if (values.json) console.log(JSON.stringify(report, null, 2));
  else {
    console.log("Design check |", report.mode, "|", revision);

    if (delta) console.log("Base:", values.base, delta.base, "| Files:", entries.length);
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
