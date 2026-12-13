import { flowLayers, type FlowStage } from "@/models/scionFlow";

export const issueWidth = 184;
export const issueHeight = 82;
export const columnStep = issueWidth + 38;
const rowStep = issueHeight + 16;
const bandGap = 32;

type Stage = FlowStage & { layer?: number };
export type Position = { x: number; y: number; bypass?: number };

export function issueLayout<T extends Stage>(stages: readonly T[]) {
  const neighbors = new Map(stages.map((stage) => [stage.id, new Set<string>()]));
  const levels = new Map(stages.map((stage) => [stage.id, stage.layer ?? 0]));
  let inferLayers = false;
  for (const stage of stages) {
    for (const id of stage.depends_on ?? []) {
      if (!neighbors.has(id) || id === stage.id) continue;
      neighbors.get(stage.id)!.add(id);
      neighbors.get(id)!.add(stage.id);
      if (levels.get(id)! >= levels.get(stage.id)!) inferLayers = true;
    }
  }
  // Older boards provide relations but no usable layer numbers.
  if (inferLayers) {
    flowLayers(stages).forEach((layer, index) => layer.forEach((stage) => levels.set(stage.id, index)));
  }

  const standalone = stages.filter((stage) => !neighbors.get(stage.id)!.size);
  const byID = new Map(stages.filter((stage) => neighbors.get(stage.id)!.size).map((stage) => [stage.id, stage]));
  const columns = [...new Set(Array.from(byID.keys(), (id) => levels.get(id)!))].sort((a, b) => a - b);
  const linked: T[] = [];
  const positions = new Map<string, Position>();
  let top = 36;

  // Keep each connected set in its own band. Center shorter columns only within that band.
  for (const stage of byID.values()) {
    if (positions.has(stage.id)) continue;
    const group = new Set([stage.id]);
    const byLayer = new Map<number, string[]>();
    for (const id of group) {
      for (const neighbor of neighbors.get(id)!) group.add(neighbor);
      const level = levels.get(id)!;
      const ids = byLayer.get(level) ?? [];
      ids.push(id);
      byLayer.set(level, ids);
    }
    const rows = Math.max(...Array.from(byLayer.values(), (ids) => ids.length));
    for (const [level, ids] of [...byLayer].sort(([a], [b]) => a - b)) {
      const x = columns.indexOf(level) * columnStep;
      ids.forEach((id, index) => {
        linked.push(byID.get(id)!);
        positions.set(id, { x, y: top + (index + (rows - ids.length) / 2) * rowStep, bypass: top - bandGap / 2 });
      });
    }
    top += (rows - 1) * rowStep + issueHeight + bandGap;
  }

  return {
    columns,
    positions,
    linked,
    standalone,
    width: columns.length ? (columns.length - 1) * columnStep + issueWidth : 0,
    height: columns.length ? top - bandGap : 0,
  };
}
