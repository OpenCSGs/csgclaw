// Collaboration flows are an optional layer on Scion rooms. Without one the room
// stays a free-form roundtable.
export type FlowKind = "linear" | "pyramid";
export type FlowChoice = "roundtable" | FlowKind;
export type FlowStatus = "waiting" | "ready" | "active" | "review" | "done";

export type FlowStage = {
  id: string;
  title: string;
  owner: string;
  owner_name?: string;
  depends_on?: string[];
  human_review?: boolean;
  approved?: boolean;
  status?: FlowStatus;
  issue?: number;
  path?: string;
  commit?: string;
};
export type CollaborationFlow = { kind: FlowKind; stages: FlowStage[] };

// An editable step. The editor keeps only the structure the user chooses; the
// dependency edges are derived from the flow kind and row position.
export type FlowRow = { id: string; title: string; owner: string; human_review: boolean };

export const maxFlowRows = 12;
export const minFlowRows: Record<FlowKind, number> = { linear: 2, pyramid: 3 };

function nextID(rows: readonly FlowRow[]) {
  let n = rows.length + 1;
  while (rows.some((row) => row.id === `s${n}`)) n++;
  return `s${n}`;
}

export function presetRows(
  kind: FlowKind,
  owners: readonly string[],
  titles: { plan: string; build: string; accept: string; lead: string; task: (n: number) => string },
): FlowRow[] {
  const pick = (i: number) => owners[i % Math.max(owners.length, 1)] ?? "";
  if (kind === "linear") {
    return [
      { id: "s1", title: titles.plan, owner: pick(0), human_review: false },
      { id: "s2", title: titles.build, owner: pick(1), human_review: false },
      { id: "s3", title: titles.accept, owner: pick(2), human_review: true },
    ];
  }
  const workers = Math.min(Math.max(owners.length - 1, 2), 3);
  return [
    { id: "s1", title: titles.lead, owner: pick(0), human_review: false },
    ...Array.from({ length: workers }, (_, i) => ({
      id: `s${i + 2}`,
      title: titles.task(i + 1),
      owner: pick(i + 1),
      human_review: false,
    })),
    { id: `s${workers + 2}`, title: titles.accept, owner: pick(0), human_review: true },
  ];
}

export function addRow(kind: FlowKind, rows: readonly FlowRow[], row: Omit<FlowRow, "id">): FlowRow[] {
  if (rows.length >= maxFlowRows) return [...rows];
  const added = { ...row, id: nextID(rows) };
  // Pyramids grow sideways: a new parallel task goes before the final stage.
  return kind === "pyramid" ? [...rows.slice(0, -1), added, rows[rows.length - 1]] : [...rows, added];
}

export function removeRow(kind: FlowKind, rows: readonly FlowRow[], id: string): FlowRow[] {
  if (rows.length <= minFlowRows[kind]) return [...rows];
  const index = rows.findIndex((row) => row.id === id);
  // The top and final stages of a pyramid anchor the shape.
  if (index < 0 || (kind === "pyramid" && (index === 0 || index === rows.length - 1))) return [...rows];
  return rows.filter((row) => row.id !== id);
}

export function moveRow(rows: readonly FlowRow[], id: string, offset: -1 | 1): FlowRow[] {
  const index = rows.findIndex((row) => row.id === id);
  const target = index + offset;
  if (index < 0 || target < 0 || target >= rows.length) return [...rows];
  const next = [...rows];
  [next[index], next[target]] = [next[target], next[index]];
  return next;
}

export function buildFlow(kind: FlowKind, rows: readonly FlowRow[]): CollaborationFlow {
  const last = rows.length - 1;
  const stages = rows.map((row, i): FlowStage => {
    let depends: string[] = [];
    if (kind === "linear") depends = i > 0 ? [rows[i - 1].id] : [];
    else if (i === last && last > 0) depends = rows.slice(1, last).map((r) => r.id);
    else if (i > 0) depends = [rows[0].id];
    return {
      id: row.id,
      title: row.title.trim(),
      owner: row.owner,
      ...(depends.length ? { depends_on: depends } : {}),
      ...(row.human_review ? { human_review: true } : {}),
    };
  });
  return { kind, stages };
}

export function rowsValid(kind: FlowKind, rows: readonly FlowRow[], owners: readonly string[]) {
  return (
    rows.length >= minFlowRows[kind] &&
    rows.length <= maxFlowRows &&
    rows.every((row) => row.title.trim().length > 0 && row.title.trim().length <= 60 && owners.includes(row.owner))
  );
}

// Layers are the longest dependency distance from a stage without inputs.
export function flowLayers(stages: readonly FlowStage[]): FlowStage[][] {
  const byID = new Map(stages.map((stage) => [stage.id, stage]));
  const depth = new Map<string, number>();
  const visit = (stage: FlowStage, seen: Set<string>): number => {
    const known = depth.get(stage.id);
    if (known !== undefined) return known;
    if (seen.has(stage.id)) return 0;
    seen.add(stage.id);
    const parents = (stage.depends_on ?? []).flatMap((id) => byID.get(id) ?? []);
    const value = parents.length ? Math.max(...parents.map((parent) => visit(parent, seen))) + 1 : 0;
    depth.set(stage.id, value);
    return value;
  };
  const layers: FlowStage[][] = [];
  for (const stage of stages) (layers[visit(stage, new Set())] ??= []).push(stage);
  return layers.filter(Boolean);
}

export function flowProgress(stages: readonly FlowStage[]) {
  return { done: stages.filter((stage) => stage.status === "done").length, total: stages.length };
}
