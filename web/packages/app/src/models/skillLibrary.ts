import { skillOriginKind, type SkillSummary } from "./skillhub";
import type { TranslateFn } from "./conversations";

export function skillDirectory(skill: SkillSummary): string {
  return skill.directory?.trim() || skill.discovery?.path.trim() || "";
}

export function skillLibrarySource(skill: SkillSummary): string {
  if (skill.install?.source) return skill.install.source;
  if (skill.discovery) return skill.discovery.tool;
  const kind = skillOriginKind(skill);
  return kind === "unknown" ? "local" : kind;
}

// Builtin installation versions are integrity fingerprints, not release labels.
export function skillLibraryVersion(skill: SkillSummary): string {
  const source = skillLibrarySource(skill);
  return source === "builtin" || source === "system"
    ? ""
    : skill.install?.version || skill.discovery?.version || skill.version || "";
}

export function skillMetadataLabel(skill: SkillSummary, t: TranslateFn): string {
  const origin = skillOriginKind({ ...skill, source: skill.install?.source || skill.source });
  const source =
    skill.discovery?.tool ||
    t(
      {
        builtin: "iaSkillsBadgeBuiltin",
        market: "iaSkillsBadgeMarket",
        local: "iaSkillsBadgeLocal",
        unknown: "profileSkillSourceUnknown",
      }[origin],
    );
  const version = skillVersionLabel(skillLibraryVersion(skill));
  return origin === "builtin" ? source : `${source} · ${version || t("iaSkillsUnversioned")}`;
}

// The backend reports per-skill read failures as stable codes; surface them on
// the affected card instead of only in the list-level banner.
export function skillReadErrorMessage(error: string | undefined, t: TranslateFn): string {
  if (!error) return "";
  if (error === "missing_metadata") return t("agentSkillMetadataMissing");
  if (error === "metadata_unavailable") return t("agentSkillMetadataUnavailableDetail");
  if (error === "invalid_metadata") return t("agentSkillInvalidMetadataDetail");
  return t("skillCheckErrorDetail", { error });
}

// A deduplicated skill remains discoverable under every app that installed it,
// including sources whose version was not selected as the library's winner.
export function skillLibrarySources(skill: SkillSummary): string[] {
  return [...new Set([skillLibrarySource(skill), ...(skill.discovery?.sources.map((source) => source.tool) ?? [])])];
}

export function skillSourceFilters(skills: readonly SkillSummary[]): { source: string; count: number }[] {
  const counts = new Map<string, number>();
  for (const skill of skills) {
    for (const source of skillLibrarySources(skill)) counts.set(source, (counts.get(source) ?? 0) + 1);
  }
  const categories = ["market", "local", "builtin"];
  const rank = (source: string) => categories.indexOf(source) + 1 || 0;
  return [...counts]
    .map(([source, count]) => ({ source, count }))
    .sort((a, b) => rank(a.source) - rank(b.source) || a.source.localeCompare(b.source));
}

export function matchesSkillQuery(skill: SkillSummary, query: string): boolean {
  const needle = query.trim().toLocaleLowerCase();
  return (
    !needle ||
    [skill.name, skill.description, ...skillLibrarySources(skill)].some((value) =>
      value?.toLocaleLowerCase().includes(needle),
    )
  );
}

export type SkillSourceDirectory = {
  path: string;
  tools: string[];
  version?: string;
  updatedAt: string;
  active: boolean;
};

// Software aliases pointing to one canonical directory are one physical skill,
// not competing versions. The selected metadata is authoritative for that path.
export function skillSourceDirectories(skill: SkillSummary): SkillSourceDirectory[] {
  const discovery = skill.discovery;
  if (!discovery) return [];
  const directories = new Map<string, SkillSourceDirectory>();
  for (const source of [discovery, ...discovery.sources]) {
    let directory = directories.get(source.path);
    if (!directory) {
      directory = {
        path: source.path,
        tools: [],
        version: source.version,
        updatedAt: source.updated_at,
        active: source.path === discovery.path,
      };
      directories.set(source.path, directory);
    }
    if (!directory.tools.includes(source.tool)) directory.tools.push(source.tool);
  }
  return [...directories.values()];
}

export function skillVersionLabel(version: string | undefined): string {
  const value = version?.trim() || "";
  return /^\d/.test(value) ? `v${value}` : value;
}
