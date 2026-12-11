import { useId } from "react";
import { CircleCheck, CircleDashed, CircleDot, CirclePause, ShieldCheck } from "lucide-react";
import type { TranslateFn } from "@/models/conversations";
import { flowLayers, type FlowStage, type FlowStatus } from "@/models/scionFlow";
import styles from "./ScionFlowGraph.module.css";

const STAGE_WIDTH = 138;
const NODE_H = 96;
const COLUMN_GAP = 36;
const GAP_Y = 34;

const statusIcons = {
  waiting: CirclePause,
  ready: CircleDashed,
  active: CircleDot,
  review: ShieldCheck,
  done: CircleCheck,
} as const;

type Props = {
  stages: readonly (FlowStage & { statusLabel?: string; dependenciesLabel?: string })[];
  horizontal?: boolean;
  t: TranslateFn;
  label: string;
  // Stages with an issue can be opened; others render as plain nodes.
  onSelect?: (stage: FlowStage, trigger: HTMLButtonElement) => void;
};

export function ScionFlowGraph({ stages, t, label, onSelect, horizontal = false }: Props) {
  const arrowID = useId();
  const layers = flowLayers(stages);
  const breadth = Math.max(1, ...layers.map((layer) => layer.length));
  const nodeWidth = horizontal ? 188 : STAGE_WIDTH;
  const gapX = horizontal ? COLUMN_GAP : 12;
  const columns = horizontal ? layers.length : breadth;
  const rows = horizontal ? breadth : layers.length;
  const width = columns * nodeWidth + Math.max(columns - 1, 0) * gapX;
  const height = rows * NODE_H + Math.max(rows - 1, 0) * GAP_Y;
  const positions = new Map<string, { x: number; y: number }>();
  layers.forEach((layer, level) => {
    const left = ((breadth - layer.length) * (nodeWidth + gapX)) / 2;
    layer.forEach((stage, index) => {
      positions.set(
        stage.id,
        horizontal
          ? { x: level * (nodeWidth + gapX), y: index * (NODE_H + GAP_Y) }
          : { x: left + index * (nodeWidth + gapX), y: level * (NODE_H + GAP_Y) },
      );
    });
  });
  const edges = stages.flatMap((stage) =>
    (stage.depends_on ?? []).flatMap((dep) => {
      const from = positions.get(dep);
      const to = positions.get(stage.id);
      if (!from || !to) return [];
      const x1 = from.x + (horizontal ? nodeWidth : nodeWidth / 2);
      const y1 = from.y + (horizontal ? NODE_H / 2 : NODE_H);
      const x2 = to.x + (horizontal ? 0 : nodeWidth / 2);
      const y2 = to.y + (horizontal ? NODE_H / 2 : 0);
      const dx = horizontal ? (x2 - x1) / 2 : 0;
      const dy = horizontal ? 0 : (y2 - y1) / 2;
      return [
        { key: `${dep}>${stage.id}`, d: `M${x1} ${y1} C${x1 + dx} ${y1 + dy} ${x2 - dx} ${y2 - dy} ${x2} ${y2}` },
      ];
    }),
  );
  return (
    <div className={styles.scroller}>
      <div className={styles.graph} style={{ width, height }} role="group" aria-label={label}>
        <svg className={styles.edges} width={width} height={height} aria-hidden="true">
          <defs>
            <marker id={arrowID} viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto">
              <path d="M0 0 L8 4 L0 8 z" className={styles.arrow} />
            </marker>
          </defs>
          {edges.map((edge) => (
            <path key={edge.key} d={edge.d} className={styles.edge} markerEnd={`url(#${arrowID})`} />
          ))}
        </svg>
        {stages.map((stage) => {
          const at = positions.get(stage.id);
          if (!at) return null;
          const status: FlowStatus = stage.status ?? "waiting";
          const Icon = statusIcons[status];
          const statusLabel = stage.statusLabel || t(`flowStatus_${status}`);
          const owner = stage.owner_name || stage.owner;
          const content = (
            <>
              <span className={styles.head}>
                <span className={styles.title} title={stage.title}>
                  {stage.title}
                </span>
                {stage.issue ? <span className={styles.issue}>#{stage.issue}</span> : null}
              </span>
              <span className={styles.owner} title={owner}>
                {owner}
              </span>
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
          const style = { left: at.x, top: at.y, width: nodeWidth, height: NODE_H };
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
        })}
      </div>
    </div>
  );
}
