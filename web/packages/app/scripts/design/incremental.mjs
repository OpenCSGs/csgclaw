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

  // The first change for a path determines whether it existed at the merge base.
  const changed = new Map();
  if (scion) {
    for (const revisions of [[base, "HEAD"], []]) {
      const { files } = JSON.parse(run("diff", ...revisions, "--name-status", "--json"));
      for (const entry of files) {
        if (!changed.has(entry.path)) changed.set(entry.path, entry.status !== "A");
      }
    }
  } else {
    const records = run("diff", "--name-status", "-z", "--no-renames", base, "--", "web").split("\0");
    for (let i = 0; i < records.length - 1; i += 2) changed.set(records[i + 1], records[i] !== "A");
    for (const file of run("ls-files", "--others", "--exclude-standard", "-z", "--", "web").split("\0")) {
      if (file && !changed.has(file)) changed.set(file, false);
    }
  }
  return {
    base,
    includes: (file) => changed.has(file),
    scan(file, source) {
      const current = scan(file, source, { includeContext: true });
      if (!changed.get(file) || !current.length) return current;
      const previous = run(scion ? "cat" : "show", base + ":" + file);
      return addedFindings(scan(file, previous, { includeContext: true }), current);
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
