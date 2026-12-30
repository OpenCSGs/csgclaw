import { parse } from "parse5";
import postcss from "postcss";
import ts from "typescript";

const controls = {
  button: [
    "Button for commands, IconButton for labeled icon actions. Preserve tab and navigation semantics.",
    "<Button onClick={save}>{label}</Button>",
  ],
  select: ["Select for fixed choices, Combobox for search.", "<Select options={options} />"],
  textarea: ["TextArea with a persistent field label.", "<Field label={label}><TextArea /></Field>"],
  input: [
    "TextInput for ordinary text fields. Keep special native input behavior.",
    "<Field label={label}><TextInput /></Field>",
  ],
  checkbox: ["Checkbox for independent selections.", "<Checkbox aria-label={label} />"],
  switch: [
    "Switch for boolean settings with an accessible name.",
    "<Switch aria-label={label} checked={enabled} onCheckedChange={toggle} />",
  ],
  navigation: [
    "Preserve section navigation, focus and aria-current. Use LinkButton only for URL destinations.",
    "<LinkButton href={url}>{label}</LinkButton>",
  ],
};
const publicImport = 'import { Button } from "@/components/ui"';
const colorValue = /#(?:[\da-f]{8}|[\da-f]{6}|[\da-f]{4}|[\da-f]{3})\b|\b(?:rgba?|hsla?|oklch)\(\s*[-+.\d%][^()]*\)/i;
const colorProperty =
  /(?:^|-)(?:color|background|border|outline|fill|stroke|shadow|decoration|caret|accent|column-rule)(?:$|-)/i;

export function scan(file, source, { includeContext = false } = {}) {
  const library = file.startsWith("web/packages/csgclaw-ui/");
  const html = file.endsWith(".html");
  const findings = [];
  const localRoles = new Set();
  function add(rule, line, value, suggestion, example, { end = line, property, context } = {}) {
    const guide = !["color", "font-size", "radius"].includes(rule)
      ? "docs/tech/web/ui-components.md"
      : html
        ? file
        : library
          ? "web/packages/csgclaw-ui/src/theme.css"
          : "web/packages/app/src/shared/styles/tokens.css";
    findings.push({
      file,
      line,
      end,
      rule,
      value,
      property,
      suggestion,
      example,
      guide,
      ...(includeContext && { context }),
    });
  }
  function declaration(prop, value, line, end, context) {
    const name = prop.replace(/[A-Z]/g, (c) => "-" + c.toLowerCase());
    const font = name === "font-size";
    const radius = /^border-(?:(?:(?:top|bottom)-(?:left|right)|(?:start|end)-(?:start|end))-)?radius$/.test(name);
    if (font || radius) {
      // PostCSS keeps function arguments together. Ignore token fallbacks and calculated geometry.
      const parts = postcss.list.space(value.replace(/\/\*[\s\S]*?\*\//g, " "));
      const literal = parts
        .flatMap((part) => part.split("/"))
        .find(
          (part) =>
            /^(?:\d*\.)?\d+(?:px|rem|em|%)$/i.test(part) && parseFloat(part) > 0 && (!font || !part.endsWith("%")),
        );
      if (!literal) return;
      const rule = font ? "font-size" : "radius";
      const role = font ? "type-body" : literal === "50%" ? "radius-full" : "radius-md";
      const advice = font
        ? "Choose a semantic type size and its line height."
        : "Check the corner role, including round controls.";
      const example = html
        ? "Use a local " + rule + " role in this document."
        : "var(--" + (library ? "csgclaw-ui-" : "") + role + ")";
      add(rule, line, literal, advice, example, { end, property: prop, context });
      return;
    }
    if (!colorProperty.test(name) && !prop.startsWith("--")) return;
    // A declaration is one review item even when a gradient contains several literals.
    const match = value.replace(/url\([^)]*\)|"[^"]*"|'[^']*'|\/\*[\s\S]*?\*\//gi, "").match(colorValue);
    if (!match) return;
    const role = /background/.test(name)
      ? "panel"
      : /border|outline/.test(name)
        ? "line"
        : /shadow/.test(name)
          ? "shadow-sm"
          : "text";
    const token = library ? "--csgclaw-ui-" + role : "--" + role;
    const muted = library ? "--csgclaw-ui-muted" : "--muted";
    const advice = html
      ? "Check local theme roles in this document."
      : role === "text"
        ? "Use a text role for body copy or var(" + muted + ") for secondary information. Verify both themes."
        : "Choose a semantic role by intent and verify both themes.";
    const local = { panel: "--paper", line: "--line", text: "--ink", "shadow-sm": "--shadow" }[role];
    const example = html
      ? localRoles.has(local)
        ? "var(" + local + ")"
        : "Define a local " + role + " role in :root and consume it with var()."
      : "var(" + token + ")";
    add("color", line, match[0], advice, example, { end, property: prop, context });
  }
  function css(text, offset = 0) {
    const sheet = postcss.parse(text, { from: file });
    if (!library)
      sheet.walkAtRules("import", (rule) => {
        const spec = rule.params.match(/^(?:url\(\s*)?["']?([^"'\s)]+)/i)?.[1];
        if (spec) dependency(spec, offset + rule.source.start.line);
      });
    if (html)
      sheet.walkDecls(/^--/, (decl) => {
        if (decl.parent.selector === ":root") localRoles.add(decl.prop);
      });
    sheet.walkDecls((decl) => {
      if (html && decl.prop.startsWith("--") && decl.parent.selector === ":root") return;
      const parents = [];
      for (let parent = decl.parent; parent && parent.type !== "root"; parent = parent.parent) {
        parents.push(parent.selector ?? "@" + parent.name + " " + parent.params);
      }
      declaration(
        decl.prop,
        decl.value,
        offset + decl.source.start.line,
        offset + decl.source.end.line,
        parents.reverse(),
      );
    });
  }
  function dependency(spec, line) {
    if (/(?:^|\/)csgclaw-ui\/(?!styles\.css$)/.test(spec) || /^@\/components\/ui\/(?!index(?:\.ts)?$)/.test(spec))
      add("private", line, spec, "Use the public entrypoint and layout wrappers.", publicImport);
    if (/^(?:radix-ui(?:\/|$)|@radix-ui\/)/.test(spec))
      add(
        "radix",
        line,
        spec,
        "Check for a shared wrapper before adding a primitive.",
        'import { DialogRoot } from "@/components/ui"',
      );
  }
  if (file.endsWith(".css")) css(source);
  else if (html) {
    function walk(node) {
      const loc = node.sourceCodeLocation;
      if (loc && node.tagName) {
        if (node.tagName === "style")
          css(source.slice(loc.startTag.endOffset, loc.endTag?.startOffset ?? loc.endOffset), loc.startTag.endLine - 1);
        const style = node.attrs.find((a) => a.name === "style");
        if (style) css("x{" + style.value + "}", loc.attrs.style.startLine - 1);
      }
      node.childNodes?.forEach(walk);
    }
    walk(parse(source, { sourceCodeLocationInfo: true }));
  } else {
    const tree = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
    if (tree.parseDiagnostics.length) throw new Error("Unable to parse " + file);
    const endLine = (node) => tree.getLineAndCharacterOfPosition(node.getEnd() - 1).line + 1;
    const line = (node) => tree.getLineAndCharacterOfPosition(node.getStart(tree)).line + 1;
    function jsxContext(node) {
      if (!includeContext) return;
      const context = [];
      for (let parent = node; parent; parent = parent.parent) {
        if (ts.isJsxElement(parent)) context.push(parent.openingElement.tagName.getText(tree));
        else if (ts.isJsxSelfClosingElement(parent)) context.push(parent.tagName.getText(tree));
        else if (
          ts.isFunctionDeclaration(parent) ||
          ts.isVariableDeclaration(parent) ||
          ts.isClassDeclaration(parent)
        ) {
          // A local binding such as "action" can recur in different components.
          if (parent.name) context.push(parent.name.getText(tree));
        }
      }
      return context.reverse();
    }
    function control(node) {
      const tag = node.tagName.getText(tree);
      if (!/^[a-z]/.test(tag)) return;
      const attr = (name) =>
        node.attributes.properties.find((a) => ts.isJsxAttribute(a) && a.name.getText(tree) === name);
      function literal(name) {
        const init = attr(name)?.initializer;
        const val = init && ts.isJsxExpression(init) ? init.expression : init;
        return val && ts.isStringLiteralLike(val) ? val.text : undefined;
      }
      if (literal("role") === "switch") {
        add("switch", line(attr("role")), 'role="switch"', ...controls.switch, { context: jsxContext(node) });
        return;
      }
      if (!["button", "select", "input", "textarea"].includes(tag)) return;
      const type = literal("type")?.toLowerCase();
      if (
        tag === "input" &&
        attr("type") &&
        ![
          "text",
          "email",
          "password",
          "tel",
          "url",
          "search",
          "number",
          "checkbox",
          "button",
          "submit",
          "reset",
        ].includes(type)
      )
        return;
      let choice = tag;
      if (tag === "input" && type === "checkbox") choice = "checkbox";
      if (tag === "input" && ["button", "submit", "reset"].includes(type)) choice = "button";
      if (tag === "button" && (attr("aria-current") || literal("role") === "tab")) choice = "navigation";
      add(
        "native",
        line(node),
        tag === "input" && type ? '<input type="' + type + '">' : "<" + tag + ">",
        ...controls[choice],
        { context: jsxContext(node) },
      );
    }
    function visit(node) {
      if (!library) {
        const imported =
          ts.isImportDeclaration(node) || ts.isExportDeclaration(node)
            ? node.moduleSpecifier
            : ts.isCallExpression(node) &&
                (node.expression.kind === ts.SyntaxKind.ImportKeyword ||
                  (ts.isIdentifier(node.expression) && node.expression.text === "require"))
              ? node.arguments[0]
              : null;
        if (imported && ts.isStringLiteralLike(imported)) dependency(imported.text, line(imported));
        if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) control(node);
      }
      if (
        ts.isJsxAttribute(node) &&
        node.name.getText(tree) === "style" &&
        node.initializer &&
        ts.isJsxExpression(node.initializer)
      ) {
        const style = node.initializer.expression;
        if (style && ts.isObjectLiteralExpression(style))
          for (const entry of style.properties) {
            if (!ts.isPropertyAssignment(entry) || ts.isComputedPropertyName(entry.name)) continue;
            const value = entry.initializer;
            if (ts.isStringLiteralLike(value)) {
              declaration(entry.name.text, value.text, line(entry), endLine(value), jsxContext(node));
            } else if (ts.isNumericLiteral(value)) {
              declaration(entry.name.text, value.text + "px", line(entry), endLine(value), jsxContext(node));
            }
          }
      }
      ts.forEachChild(node, visit);
    }
    visit(tree);
  }
  return findings;
}
