import { useId } from "react";
import { CircleCheck, CircleDashed, CircleDot, CirclePause, ShieldCheck } from "lucide-react";
import type { TranslateFn } from "@/models/conversations";
import { flowLayers, type FlowStage, type FlowStatus } from "@/models/scionFlow";
import styles from "./ScionFlowGraph.module.css";

const NODE_W = 138;
const NODE_H = 96;
const GAP_X = 12;
const GAP_Y = 34;

const statusIcons = {
  waiting: CirclePause,
  ready: CircleDashed,
  active: CircleDot,
  review: ShieldCheck,
  done: CircleCheck,
} as const;

type Props = {
  stages: readonly FlowStage[];
  t: TranslateFn;
  label: string;
  // Stages with an issue can be opened; others render as plain nodes.
  onSelect?: (stage: FlowStage, trigger: HTMLButtonElement) => void;
};

export function ScionFlowGraph({ stages, t, label, onSelect }: Props) {
  const arrowID = useId();
  const layers = flowLayers(stages);
  const columns = Math.max(1, ...layers.map((layer) => layer.length));
  const width = columns * NODE_W + (columns - 1) * GAP_X;
  const height = layers.length * NODE_H + Math.max(layers.length - 1, 0) * GAP_Y;
  const positions = new Map<string, { x: number; y: number }>();
  layers.forEach((layer, row) => {
    const span = layer.length * NODE_W + (layer.length - 1) * GAP_X;
    const left = (width - span) / 2;
    layer.forEach((stage, col) => {
      positions.set(stage.id, { x: left + col * (NODE_W + GAP_X), y: row * (NODE_H + GAP_Y) });
    });
  });
  const edges = stages.flatMap((stage) =>
    (stage.depends_on ?? []).flatMap((dep) => {
      const from = positions.get(dep);
      const to = positions.get(stage.id);
      if (!from || !to) return [];
      const x1 = from.x + NODE_W / 2;
      const y1 = from.y + NODE_H;
      const x2 = to.x + NODE_W / 2;
      const y2 = to.y;
      const bend = (y2 - y1) / 2;
      return [{ key: `${dep}>${stage.id}`, d: `M${x1} ${y1} C${x1} ${y1 + bend} ${x2} ${y2 - bend} ${x2} ${y2}` }];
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
          const statusLabel = t(`flowStatus_${status}`);
          const owner = stage.owner_name || stage.owner;
          const content = (
            <>
              <span className={styles.head}>
                <span className={styles.title}>{stage.title}</span>
                {stage.issue ? <span className={styles.issue}>#{stage.issue}</span> : null}
              </span>
              <span className={styles.owner}>{owner}</span>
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
          const style = { left: at.x, top: at.y, width: NODE_W, height: NODE_H };
          const description = `${stage.title}, ${owner}, ${statusLabel}${stage.human_review ? `, ${t("flowHumanReview")}` : ""}`;
          return onSelect && stage.issue ? (
            <button
              key={stage.id}
              type="button"
              className={styles.node}
              style={style}
              data-status={status}
              aria-label={description + `, #${stage.issue}`}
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
