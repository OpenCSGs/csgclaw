# Full design check

Run from the repository root after installing the web workspace with its frozen lockfile. No server, account or page fixtures are needed.

```sh
pnpm --dir web/packages/app design:check --all --summary
pnpm --dir web/packages/app design:check --all
pnpm --dir web/packages/app --silent design:check --all --json > design-report.json
pnpm --dir web/packages/app --silent design:registry > component-registry.json
pnpm --dir web/packages/app design:test
```

The default is a full scan. Use --root with an absolute checkout path to inspect another revision. The revision identifies the Scion or Git checkout HEAD. If the revision cannot be read, the report marks it as unverified. The scan also includes uncommitted files. Use a clean checkout for reproducible results. All findings are advisory. Exit 0 means the scan finished, including when it found candidates. Exit 2 indicates an incomplete scan or invalid arguments.

## Coverage

The inventory includes application source, public scripts and styles, HTML entrypoints, and shared UI source. Test files, declarations, generated output and fixtures are excluded. UI Lab samples and the two theme definition files are listed separately for manual review. Standalone HTML checks embedded styles and style attributes without executing scripts or inspecting user content. Shared primitives may use native elements and Radix internally.

| Rule | Inspect | Decision |
| --- | --- | --- |
| color | Static hex, RGB, HSL and OKLCH in CSS and literal JSX style properties | Check the semantic role in both themes. A secondary count might use var(--muted). A gradient counts once per declaration. |
| font-size | Positive px, rem or em literals in font-size, including React numeric values | Pick a semantic type role and verify line height, wrapping and translations. |
| radius | Positive px, rem, em or percentage literals in border-radius and physical or logical corners | Check all four corners, elliptical values and circular controls. Use a radius role that preserves the intended shape. |
| native | Buttons, ordinary form controls and selectors | Consider [shared controls](ui-components.md). Keep section navigation semantics and keyboard behavior. Specialized native controls such as radio and file inputs require manual review. |
| switch | Native elements with a literal switch role | Review accessible labeling and controlled state before switching to Switch. |
| private | Static imports, literal dynamic imports, re-exports and CSS imports of private UI paths | Use public exports. The public package stylesheet is valid. |
| radix | Direct app imports of Radix primitives | Look for a library wrapper and document any gap. |

## Reading the output

The JSON report contains groups, files, totals and findings. Each finding records its file, start and end lines, owner, rule, matched value, suggestion, example and repository reference. For colors the value is the first matched literal in a declaration. The example is a candidate to evaluate, never an automatic edit. File records include zero-hit entries, their scope and manual status.

Review dynamic expressions, computed styles, utility classes, custom interactions and visual results separately using the [interaction rules](interaction-design.md). A clean scan leaves manual status unverified. Record confirmed defects, exceptions and reasons in the owning review.

## Component registry

Run `pnpm --dir web/packages/app --silent design:registry` for deterministic JSON. The command reads the workspace package version and public source entry. It follows TypeScript re-exports and records public names, component families and paths relative to the UI source directory. Type aliases, hooks and React contexts are excluded. Discovery expects PascalCase components returning React elements or classes with a render method. Audit unusual renderers manually.

Add `design.meta.json` beside a component implementation. Key entries by public export name. See [Slider](../../../web/packages/csgclaw-ui/src/components/Slider/design.meta.json) for usage, exception, strategy, a JSX expression and library tokens. An optional replacement must name a current public component. Examples are checked by TypeScript against the app entrypoint without executing them. Invalid metadata fails generation. Undocumented components remain discoverable under `missingMetadata`. Inclusion in the registry does not imply an active detection rule.

## Comparing revisions

Run `pnpm --dir web/packages/app design:check --base main` in Scion, or use `--base origin/main` in Git. Use the actual target ref and refresh it first. This local command compares the merge base with the current working tree, including uncommitted changes and non-ignored new files. Combine with `--summary` or `--json`, never with `--all`. Reports include the target and resolved base. Scion needs access to the repository server. A missing base or failed read is an incomplete scan.

Only changed files still in the inventory are listed. For each scanned path, subtract previous matches by rule, property, value and available CSS selector or JSX ancestry, counting duplicates independently of line numbers. Renamed files are treated as new paths. Review ambiguous duplicates, dynamic styles, theme changes and deleted controls manually. Use the [frontend review checklist and MR template](frontend-review.zh.md) to record results.

The inventory command and scanner share file discovery. The JSON `pages` list counts each source page directory once. Check redirects, aliases, overlays and wrappers against the [coverage register](design-coverage.md). HTML entries are reported separately. The two theme sources and UI Lab examples keep their own manual scope.

For type and radius, each declaration yields at most one candidate, with the first literal and the full line range. React numeric style values use px. Zero, inherited values, relative font percentages, variable fallbacks, calculated geometry and custom property definitions are excluded from these two rules. Manually inspect shorthand fonts, computed JSX, utility classes and CSS functions. Keep native control and color review active.

For a manual cross-check, run the same scanner on both trees with `--root` and `--json`. Compare file, rule, property, value and surrounding selector or JSX. Check repeated occurrences separately when lines move. Record new findings with the role, consumer, evidence, owner and follow-up issue. Until [#481](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/481) is calibrated, findings remain advisory. Scan completion and browser acceptance are separate decisions.

The registry type-checks metadata examples together using public imports so that a Field can contain a TextInput. Every referenced theme token must use the library namespace and exist in the theme. Run `design:test` to cover discovery, inventory, rules and registry validation.
