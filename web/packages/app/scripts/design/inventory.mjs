import { readdirSync } from "node:fs";
import { join } from "node:path";
import { URL, fileURLToPath } from "node:url";
import process from "node:process";
import console from "node:console";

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
    local.match(/^src\/pages\/([^/]+)\//)?.[1] ??
    (local.startsWith("src/components/business/")
      ? "business"
      : local.startsWith("src/bootstrap/UiLab/")
        ? "UI Lab"
        : "shared & shell")
  );
}

export function inventory(root = defaultRoot) {
  const themeFiles = new Set([app + "src/shared/styles/tokens.css", ui + "theme.css"]);
  return inputFiles(root).map((file) => {
    const owner = group(file);
    const scope = themeFiles.has(file) ? "theme" : owner === "UI Lab" ? "lab" : "source";
    const component = file.match(
      /^web\/packages\/(?:app\/src\/components\/business|csgclaw-ui\/src\/components)\/([^/]+)\//,
    )?.[1];
    return { file, owner, component, scope, manual: "unverified" };
  });
}
export function summarizeInventory(files) {
  const pages = [
    ...new Set(files.filter((x) => x.file.match(/^web\/packages\/app\/src\/pages\/[^/]+\//)).map((x) => x.owner)),
  ];
  const entries = files.filter((x) => x.file.endsWith(".html")).map((x) => x.file);
  return { pages, entries };
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const files = inventory();
  console.log(JSON.stringify({ ...summarizeInventory(files), files }, null, 2));
}
