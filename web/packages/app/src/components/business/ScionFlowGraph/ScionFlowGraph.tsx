import { useId, useState } from "react";
import { CircleCheck, CircleDashed, CircleDot, CirclePause, ShieldCheck } from "lucide-react";
import type { TranslateFn } from "@/models/conversations";
import { flowLayers, type FlowStage, type FlowStatus } from "@/models/scionFlow";
import { columnStep, issueHeight, issueLayout, issueWidth, type Position } from "./issueLayout";
import styles from "./ScionFlowGraph.module.css";

const STAGE_WIDTH = 138;
const NODE_H = 96;
const GAP_Y = 34;

const statusIcons = {
  waiting: CirclePause,
  ready: CircleDashed,
  active: CircleDot,
  review: ShieldCheck,
  done: CircleCheck,
} as const;

type GraphStage = FlowStage & { statusLabel?: string; dependenciesLabel?: string; layer?: number };

type Props = {
  stages: readonly GraphStage[];
  criticalEdges?: ReadonlySet<string>;
  horizontal?: boolean;
  t: TranslateFn;
  label: string;
  // Stages with an issue can be opened; others render as plain nodes.
  onSelect?: (stage: FlowStage, trigger: HTMLButtonElement) => void;
};

export function ScionFlowGraph({ stages, t, label, onSelect, horizontal = false, criticalEdges }: Props) {
  const arrowID = useId();
  const [active, setActive] = useState("");
  const issues = horizontal ? issueLayout(stages) : null;
  const layers = issues ? [] : flowLayers(stages);
  const breadth = Math.max(1, ...layers.map((layer) => layer.length));
  const nodeWidth = issues ? issueWidth : STAGE_WIDTH;
  const nodeHeight = issues ? issueHeight : NODE_H;
  const width = issues?.width ?? breadth * STAGE_WIDTH + (breadth - 1) * 12;
  const height = issues?.height ?? layers.length * NODE_H + Math.max(layers.length - 1, 0) * GAP_Y;
  const positions = issues?.positions ?? new Map<string, Position>();
  layers.forEach((layer, level) => {
    const left = ((breadth - layer.length) * (STAGE_WIDTH + 12)) / 2;
    layer.forEach((stage, index) => {
      positions.set(stage.id, { x: left + index * (STAGE_WIDTH + 12), y: level * (NODE_H + GAP_Y) });
    });
  });
  const edges = stages.flatMap((stage) => {
    const to = positions.get(stage.id);
    if (!to) return [];
    const incoming = (stage.depends_on ?? []).filter((dep) => positions.has(dep));
    // Route longer dependencies above the others and give each arrow its own endpoint.
    if (issues)
      incoming.sort((a, b) => {
        const first = positions.get(a)!;
        const second = positions.get(b)!;
        return first.x - second.x || first.y - second.y;
      });
    return incoming.map((dep, index) => {
      const from = positions.get(dep)!;
      const x1 = from.x + (horizontal ? nodeWidth : nodeWidth / 2);
      const y1 = from.y + (horizontal ? nodeHeight / 2 : nodeHeight);
      const x2 = to.x + (horizontal ? 0 : nodeWidth / 2);
      const bypass = from.bypass !== undefined && to.x - from.x > columnStep;
      const offset = (index - (incoming.length - 1) / 2) * Math.min(16, (nodeHeight - 20) / incoming.length);
      const y2 = to.y + (horizontal ? nodeHeight / 2 + offset : 0);
      const dx = horizontal ? (x2 - x1) / 2 : 0;
      const dy = horizontal ? 0 : (y2 - y1) / 2;
      // Take long edges around the intervening cards through the gap above the band.
      const d = bypass
        ? `M${x1} ${y1} C${x1 + 24} ${y1} ${x1 + 8} ${from.bypass} ${x1 + 32} ${from.bypass} H${x2 - 32} C${x2 - 8} ${from.bypass} ${x2 - 24} ${y2} ${x2} ${y2}`
        : `M${x1} ${y1} C${x1 + dx} ${y1 + dy} ${x2 - dx} ${y2 - dy} ${x2} ${y2}`;
      const key = `${dep}>${stage.id}`;
      return { key, d, highlighted: active === dep || active === stage.id, critical: criticalEdges?.has(key) };
    });
  });

  function renderStage(stage: GraphStage) {
    const at = positions.get(stage.id);
    const status: FlowStatus = stage.status ?? "waiting";
    const Icon = statusIcons[status];
    const statusLabel = stage.statusLabel || t(`flowStatus_${status}`);
    const owner = stage.owner_name || stage.owner || (issues ? t("scionNoOwner") : "");
    const content = (
      <>
        <span className={styles.head}>
          <span className={styles.title} title={stage.title}>
            {stage.title}
          </span>
          {stage.issue ? <span className={styles.issue}>#{stage.issue}</span> : null}
        </span>
        {(!issues || stage.owner) && (
          <span className={styles.owner} title={owner}>
            {owner}
          </span>
        )}
        <span className={styles.status}>
          <Icon size={13} aria-hidden="true" />
          <span>{statusLabel}</span>
          {stage.human_review ? (
            <span className={styles.gate} title={t("flowHumanReview")}>
              <ShieldCheck size={12} aria-hidden="true" />
            </span>
          ) : null}
        </span>
      </>
    );
    const style = at ? { left: at.x, top: at.y, width: nodeWidth, height: nodeHeight } : undefined;
    const description = `${stage.title}, ${owner}, ${statusLabel}${stage.human_review ? `, ${t("flowHumanReview")}` : ""}`;
    return onSelect && stage.issue ? (
      <button
        key={stage.id}
        type="button"
        className={styles.node}
        style={style}
        data-status={status}
        aria-label={[description, `#${stage.issue}`, stage.dependenciesLabel].filter(Boolean).join(", ")}
        title={[stage.title, owner, statusLabel, stage.dependenciesLabel].filter(Boolean).join(" · ")}
        aria-haspopup="dialog"
        onPointerEnter={issues && at ? () => setActive(stage.id) : undefined}
        onPointerLeave={issues && at ? () => setActive("") : undefined}
        onFocus={issues && at ? () => setActive(stage.id) : undefined}
        onBlur={issues && at ? () => setActive("") : undefined}
        onClick={(event) => onSelect(stage, event.currentTarget)}
      >
        {content}
      </button>
    ) : (
      <div
        key={stage.id}
        className={styles.node}
        style={style}
        data-status={status}
        aria-label={description}
        role="group"
      >
        {content}
      </div>
    );
  }

  const graph = (
    <div className={styles.scroller}>
      <div
        className={styles.graph}
        style={{ width, height }}
        role={issues ? undefined : "group"}
        aria-label={issues ? undefined : label}
      >
        {issues?.columns.map((level, index) => (
          <span key={level} className={styles.layer} style={{ left: index * columnStep }}>
            {t("scionLayer", { n: level })}
          </span>
        ))}
        {issues && edges.some((edge) => edge.critical) && <span className={styles.critical}>{t("scionCritical")}</span>}
        <svg className={styles.edges} width={width} height={height} aria-hidden="true">
          <defs>
            <marker
              id={arrowID}
              viewBox="0 0 8 8"
              refX="7"
              refY="4"
              markerWidth="7"
              markerHeight="7"
              markerUnits={issues ? "userSpaceOnUse" : undefined}
              orient="auto"
            >
              <path d="M0 0 L8 4 L0 8 z" className={styles.arrow} />
            </marker>
          </defs>
          {edges.map((edge) => (
            <path
              key={edge.key}
              d={edge.d}
              className={styles.edge}
              data-critical={edge.critical || undefined}
              data-highlighted={edge.highlighted || undefined}
              markerEnd={`url(#${arrowID})`}
            />
          ))}
        </svg>
        {(issues?.linked ?? stages).map(renderStage)}
      </div>
    </div>
  );
  if (!issues) return graph;
  return (
    <div role="group" aria-label={label} className={styles.issues}>
      {issues.linked.length > 0 && graph}
      {issues.standalone.length > 0 && (
        <>
          <div className={styles.separate}>{t("scionUnconnectedIssues", { count: issues.standalone.length })}</div>
          <div className={styles.grid}>{issues.standalone.map(renderStage)}</div>
        </>
      )}
    </div>
  );
}
