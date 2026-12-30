import console from "node:console";
import process from "node:process";
import { readFileSync, existsSync, readdirSync } from "node:fs";
import { dirname, join, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";

const app = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const json = (file) => JSON.parse(readFileSync(file, "utf8"));
const printable = (diagnostics) =>
  diagnostics.map((d) => ts.flattenDiagnosticMessageText(d.messageText, " ")).join("\n");

export function publicComponents(program, entry, src) {
  const checker = program.getTypeChecker();
  const module = checker.getSymbolAtLocation(program.getSourceFile(entry));
  const components = [];
  for (const symbol of checker.getExportsOfModule(module)) {
    const name = symbol.getName();
    if (!/^[A-Z]/.test(name)) continue;
    const alias = symbol.flags & ts.SymbolFlags.Alias;
    if (alias && checker.getTypeOnlyAliasDeclaration(symbol)) continue;
    const target = alias ? checker.getAliasedSymbol(symbol) : symbol;
    const declaration = target.valueDeclaration;
    if (!declaration) continue;
    const type = checker.getTypeOfSymbolAtLocation(target, declaration);
    // Context objects are callable under React 19 but are not UI controls.
    if (type.getProperty("Provider") && type.getProperty("Consumer")) continue;
    const callable = type.getCallSignatures().some((signature) => {
      const result = checker.getReturnTypeOfSignature(signature);
      return (result.isUnion() ? result.types : [result]).some(
        (t) => t.getProperty("props") && t.getProperty("type") && t.getProperty("key"),
      );
    });
    const classComponent = type.getConstructSignatures().some((sig) => sig.getReturnType().getProperty("render"));
    if (!callable && !classComponent) continue;
    const source = relative(src, declaration.getSourceFile().fileName).split(sep).join("/");
    components.push({ name, family: source.match(/^components\/([^/]+)\//)?.[1] ?? name, source });
  }
  return components.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
}

export function registry(loadMetadata = json) {
  const pkg = resolve(app, "../csgclaw-ui");
  const info = json(join(pkg, "package.json"));
  const src = join(pkg, "src");
  const entry = resolve(pkg, info.exports["."]["csgclaw-source"]);
  const metadata = new Map();
  for (const dir of readdirSync(join(src, "components")).sort()) {
    const path = join(src, "components", dir, "design.meta.json");
    if (!existsSync(path)) continue;
    for (const [name, data] of Object.entries(loadMetadata(path))) {
      if (metadata.has(name)) throw new Error("Duplicate metadata: " + name);
      metadata.set(name, { dir, data });
    }
  }
  const config = ts.readConfigFile(join(app, "tsconfig.json"), ts.sys.readFile);
  if (config.error) throw new Error(printable([config.error]));
  const options = ts.convertCompilerOptionsFromJson(config.config.compilerOptions, app);
  if (options.errors.length) throw new Error(printable(options.errors));
  const host = ts.createCompilerHost(options.options);
  const sample = join(app, "design-examples.tsx");
  const read = host.readFile;
  const code = [...metadata]
    .map(([name, { data }]) => {
      if (
        !/^[A-Z]\w*$/.test(name) ||
        !new RegExp("<" + name + "(?:\\s|/|>)").test(data.example) ||
        !data.usage?.trim() ||
        !data.exception?.trim() ||
        !data.strategy?.trim() ||
        !Array.isArray(data.tokens) ||
        data.tokens.some((token) => typeof token !== "string" || !token.startsWith("--csgclaw-ui-"))
      )
        throw new Error("Incomplete metadata: " + name);
      return "export const example" + name + " = (" + data.example + ");";
    })
    .join("\n");
  const imports = "import { " + [...metadata.keys()].join(", ") + ' } from "@/components/ui";\n';
  host.readFile = (file) => (file === sample ? imports + code : read(file));
  const program = ts.createProgram([entry, join(src, "styles.css.d.ts"), sample], options.options, host);
  const errors = [
    ...program.getOptionsDiagnostics(),
    ...program.getSyntacticDiagnostics(),
    ...program.getSemanticDiagnostics(),
  ];
  if (errors.length) throw new Error(printable(errors));
  const components = publicComponents(program, entry, src);
  const tokens = new Set(
    Array.from(readFileSync(join(src, "theme.css"), "utf8").matchAll(/(--csgclaw-ui-[\w-]+)\s*:/g), (m) => m[1]),
  );
  for (const [name, { dir, data }] of metadata) {
    const component = components.find((c) => c.name === name);
    if (!component || component.family !== dir) throw new Error("Stale metadata: " + name);
    for (const token of data.tokens) if (!tokens.has(token)) throw new Error(name + ": unknown theme token " + token);
    if (data.replacement && !components.some((c) => c.name === data.replacement))
      throw new Error("Unknown replacement: " + data.replacement);
    component.metadata = data;
  }
  return {
    package: info.name,
    version: info.version,
    entry: info.exports["."]["csgclaw-source"],
    components,
    missingMetadata: components.filter((c) => !c.metadata).map((c) => c.name),
  };
}
if (process.argv[1] === fileURLToPath(import.meta.url)) console.log(JSON.stringify(registry(), null, 2));
