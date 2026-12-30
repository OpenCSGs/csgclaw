import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { join } from "node:path";
import { scan } from "./rules.mjs";

export function comparison(root, target) {
  if (!target || target.startsWith("-")) throw new Error("Expected a target revision after --base");
  const scion = existsSync(join(root, ".scion/state.json"));
  const run = (...args) =>
    execFileSync(scion ? "scn" : "git", args, {
      cwd: root,
      encoding: "utf8",
      maxBuffer: 32 * 1024 * 1024,
      stdio: ["ignore", "pipe", "pipe"],
    });
  const base = run("merge-base", target, "HEAD").trim();
  if (!base) throw new Error("No common ancestor with " + target);

  let changed;
  if (scion) {
    const diff = (...revisions) => JSON.parse(run("diff", ...revisions, "--name-status", "--json")).files;
    changed = scionChanges(diff(base, "HEAD"), diff());
  } else {
    changed = new Map();
    const deleted = new Set();
    const records = run("diff", "--name-status", "-z", "--no-renames", base, "--", "web").split("\0");
    for (let i = 0; i < records.length - 1; i += 2) {
      const file = records[i + 1];
      if (records[i] === "D") deleted.add(file);
      else changed.set(file, records[i] !== "A");
    }
    // A deleted path may still exist locally. Only inspect it if Git lists it as unignored.
    for (const file of run("ls-files", "--others", "--exclude-standard", "-z", "--", "web").split("\0")) {
      if (file && !changed.has(file)) changed.set(file, deleted.has(file));
    }
  }
  return {
    base,
    includes: (file) => changed.has(file),
    scan(file, source) {
      const current = scanVersion(file, source);
      if (!changed.get(file) || !current.length) return current;
      const previous = run(scion ? "cat" : "show", base + ":" + file);
      return addedFindings(scanVersion(file, previous), current);
    },
  };
}

// Count occurrences per file. Moving an existing declaration down a line is harmless.
function addedFindings(previous, current) {
  const key = ({ rule, property, value, context }) => JSON.stringify([rule, property, value, context]);
  const remaining = new Map();
  for (const hit of previous) remaining.set(key(hit), (remaining.get(key(hit)) ?? 0) + 1);
  return current.filter((hit) => {
    const id = key(hit);
    const count = remaining.get(id);
    if (!count) return true;
    remaining.set(id, count - 1);
    return false;
  });
}

function scanVersion(file, source) {
  // PostCSS preserves line endings inside selectors, which are part of the identity.
  return scan(file, source.replace(/\r\n?/g, "\n"), { includeContext: true });
}

// Each path maps to whether it existed at the merge base.
export function scionChanges(committed, local) {
  const initial = new Map(committed.map((entry) => [entry.path, entry]));
  const final = new Map(initial);
  for (const entry of local) final.set(entry.path, entry);

  const changed = new Map();
  for (const [file, last] of final) {
    const first = initial.get(file) ?? last;
    if (last.status === "D") continue;
    if (first.old_id === last.new_id && first.old_mode === last.new_mode) continue;
    changed.set(file, first.status !== "A");
  }
  return changed;
}
