import { imEventsConnected, subscribeIMConnection } from "@/shared/realtime/imEvents";
import { memo, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import type { ReactNode } from "react";
import { ArrowDown, Brain, ChevronDown, ChevronRight, Clock3 } from "lucide-react";
import { ToolOutput } from "@/components/business/ToolOutput";
import { Button } from "@/components/ui";
import {
  failedProgressTool,
  formatProgressToolDuration,
  progressActive,
  progressDuration,
  progressGroups,
  progressToolAction,
  progressToolStatus,
  succeededProgressTool,
  terminalTool,
  toolRowSummary,
} from "@/models/turnProgress";
import type { ProgressGroup, ProgressTool, TurnProgress as Progress } from "@/models/turnProgress";
import { videoProgressTiming } from "@/models/videoGeneration";
import type { IMMessage, TranslateFn } from "@/models/conversations";
import styles from "./TurnProgress.module.css";
import { ModelRetryHistory, ModelRetryStatus, TurnFailure } from "./ModelRequestFeedback";

const PROCESS_ICON_SIZE = 16;
const DISCLOSURE_ICON_SIZE = 14;

function DisclosureIcon({ open }: { open: boolean }) {
  const Icon = open ? ChevronDown : ChevronRight;
  return <Icon className={styles.disclosureIcon} size={DISCLOSURE_ICON_SIZE} aria-hidden="true" />;
}

type ActionIconProps = {
  "aria-hidden"?: boolean | "true" | "false";
  className?: string;
  size?: number;
};

function ActionIcon({ children, size = 16, ...props }: ActionIconProps & { children: ReactNode }) {
  return (
    <svg {...props} width={size} height={size} viewBox="0 0 16 16" fill="none" xmlns="http://www.w3.org/2000/svg">
      {children}
    </svg>
  );
}

function SearchActionIcon(props: ActionIconProps) {
  return (
    <ActionIcon {...props}>
      <path
        d="M14 14L11.1 11.1M12.6667 7.33333C12.6667 10.2789 10.2789 12.6667 7.33333 12.6667C4.38781 12.6667 2 10.2789 2 7.33333C2 4.38781 4.38781 2 7.33333 2C10.2789 2 12.6667 4.38781 12.6667 7.33333Z"
        stroke="currentColor"
        strokeWidth="1.33333"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </ActionIcon>
  );
}

function ReadActionIcon(props: ActionIconProps) {
  return (
    <ActionIcon {...props}>
      <path
        d="M1.61342 8.47545C1.52262 8.33169 1.47723 8.25981 1.45182 8.14894C1.43273 8.06567 1.43273 7.93433 1.45182 7.85106C1.47723 7.74019 1.52262 7.66831 1.61341 7.52455C2.36369 6.33656 4.59693 3.33333 8.00027 3.33333C11.4036 3.33333 13.6369 6.33656 14.3871 7.52455C14.4779 7.66831 14.5233 7.74019 14.5487 7.85106C14.5678 7.93433 14.5678 8.06567 14.5487 8.14894C14.5233 8.25981 14.4779 8.33169 14.3871 8.47545C13.6369 9.66344 11.4036 12.6667 8.00027 12.6667C4.59693 12.6667 2.36369 9.66344 1.61342 8.47545Z"
        stroke="currentColor"
        strokeWidth="1.33333"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <path
        d="M8.00027 10C9.10484 10 10.0003 9.10457 10.0003 8C10.0003 6.89543 9.10484 6 8.00027 6C6.8957 6 6.00027 6.89543 6.00027 8C6.00027 9.10457 6.8957 10 8.00027 10Z"
        stroke="currentColor"
        strokeWidth="1.33333"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </ActionIcon>
  );
}

function ListActionIcon(props: ActionIconProps) {
  return (
    <ActionIcon {...props}>
      <path
        d="M14 8L6 8M14 4L6 4M14 12L6 12M3.33333 8C3.33333 8.36819 3.03486 8.66667 2.66667 8.66667C2.29848 8.66667 2 8.36819 2 8C2 7.63181 2.29848 7.33333 2.66667 7.33333C3.03486 7.33333 3.33333 7.63181 3.33333 8ZM3.33333 4C3.33333 4.36819 3.03486 4.66667 2.66667 4.66667C2.29848 4.66667 2 4.36819 2 4C2 3.63181 2.29848 3.33333 2.66667 3.33333C3.03486 3.33333 3.33333 3.63181 3.33333 4ZM3.33333 12C3.33333 12.3682 3.03486 12.6667 2.66667 12.6667C2.29848 12.6667 2 12.3682 2 12C2 11.6318 2.29848 11.3333 2.66667 11.3333C3.03486 11.3333 3.33333 11.6318 3.33333 12Z"
        stroke="currentColor"
        strokeWidth="1.33333"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </ActionIcon>
  );
}

function EditActionIcon(props: ActionIconProps) {
  return (
    <ActionIcon {...props}>
      <path
        d="M8 13.3333H14M2.00002 13.3333H3.11638C3.4425 13.3333 3.60556 13.3333 3.75901 13.2965C3.89506 13.2638 4.02512 13.21 4.14441 13.1368C4.27897 13.0544 4.39427 12.9391 4.62487 12.7085L13 4.33333C13.5523 3.78104 13.5523 2.88561 13 2.33333C12.4478 1.78104 11.5523 1.78104 11 2.33333L2.62486 10.7085C2.39425 10.9391 2.27895 11.0544 2.1965 11.1889C2.12339 11.3082 2.06952 11.4383 2.03686 11.5744C2.00002 11.7278 2.00002 11.8909 2.00002 12.217V13.3333Z"
        stroke="currentColor"
        strokeWidth="1.33333"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </ActionIcon>
  );
}

function ExecuteActionIcon(props: ActionIconProps) {
  return (
    <ActionIcon {...props}>
      <path
        d="M2.66667 11.3333L6.66667 7.33333L2.66667 3.33333M8 12.6667H13.3333"
        stroke="currentColor"
        strokeWidth="1.33333"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </ActionIcon>
  );
}

function WebActionIcon(props: ActionIconProps) {
  return (
    <ActionIcon {...props}>
      <g clipPath="url(#turn-progress-web-icon-clip)">
        <path
          d="M1.33333 8H14.6667M1.33333 8C1.33333 11.6819 4.3181 14.6667 8 14.6667M1.33333 8C1.33333 4.3181 4.3181 1.33333 8 1.33333M14.6667 8C14.6667 11.6819 11.6819 14.6667 8 14.6667M14.6667 8C14.6667 4.3181 11.6819 1.33333 8 1.33333M8 1.33333C9.66752 3.1589 10.6152 5.52802 10.6667 8C10.6152 10.472 9.66752 12.8411 8 14.6667M8 1.33333C6.33248 3.1589 5.38483 5.52802 5.33333 8C5.38483 10.472 6.33248 12.8411 8 14.6667"
          stroke="currentColor"
          strokeWidth="1.33333"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </g>
      <defs>
        <clipPath id="turn-progress-web-icon-clip">
          <rect width="16" height="16" fill="white" />
        </clipPath>
      </defs>
    </ActionIcon>
  );
}

function LoadActionIcon(props: ActionIconProps) {
  return (
    <ActionIcon {...props}>
      <path
        d="M6 12.3333H10M4.4 1.33333H11.6C11.9734 1.33333 12.1601 1.33333 12.3027 1.406C12.4281 1.46991 12.5301 1.5719 12.594 1.69734C12.6667 1.83995 12.6667 2.02663 12.6667 2.4V3.78301C12.6667 4.10913 12.6667 4.27219 12.6298 4.42564C12.5972 4.56169 12.5433 4.69175 12.4702 4.81105C12.3877 4.9456 12.2724 5.0609 12.0418 5.29151L10.0876 7.24575C9.82357 7.50976 9.69156 7.64177 9.6421 7.79399C9.5986 7.92788 9.5986 8.07212 9.6421 8.20601C9.69156 8.35823 9.82357 8.49024 10.0876 8.75425L12.0418 10.7085C12.2724 10.9391 12.3877 11.0544 12.4702 11.189C12.5433 11.3083 12.5972 11.4383 12.6298 11.5744C12.6667 11.7278 12.6667 11.8909 12.6667 12.217V13.6C12.6667 13.9734 12.6667 14.1601 12.594 14.3027C12.5301 14.4281 12.4281 14.5301 12.3027 14.594C12.1601 14.6667 11.9734 14.6667 11.6 14.6667H4.4C4.02663 14.6667 3.83995 14.6667 3.69734 14.594C3.5719 14.5301 3.46991 14.4281 3.406 14.3027C3.33333 14.1601 3.33333 13.9734 3.33333 13.6V12.217C3.33333 11.8909 3.33333 11.7278 3.37017 11.5744C3.40284 11.4383 3.45671 11.3083 3.52981 11.189C3.61227 11.0544 3.72757 10.9391 3.95817 10.7085L5.91242 8.75425C6.17643 8.49024 6.30844 8.35823 6.3579 8.20601C6.4014 8.07212 6.4014 7.92788 6.3579 7.79399C6.30844 7.64177 6.17643 7.50976 5.91242 7.24575L3.95817 5.29151C3.72757 5.0609 3.61227 4.9456 3.52981 4.81105C3.45671 4.69175 3.40284 4.56169 3.37017 4.42564C3.33333 4.27219 3.33333 4.10913 3.33333 3.78301V2.4C3.33333 2.02663 3.33333 1.83995 3.406 1.69734C3.46991 1.5719 3.5719 1.46991 3.69734 1.406C3.83995 1.33333 4.02663 1.33333 4.4 1.33333Z"
        stroke="currentColor"
        strokeWidth="1.33333"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </ActionIcon>
  );
}

function ToolActionIcon(props: ActionIconProps) {
  return (
    <ActionIcon {...props}>
      <path
        d="M10.4209 5.08758C10.1569 4.82357 10.0249 4.69156 9.97544 4.53934C9.93193 4.40545 9.93193 4.26122 9.97544 4.12732C10.0249 3.9751 10.1569 3.8431 10.4209 3.57909L12.3132 1.68684C11.811 1.45975 11.2536 1.33333 10.6667 1.33333C8.45753 1.33333 6.66667 3.12419 6.66667 5.33333C6.66667 5.66069 6.70599 5.97887 6.78018 6.28339C6.85961 6.60949 6.89933 6.77255 6.89228 6.87555C6.8849 6.98339 6.86882 7.04077 6.81909 7.13674C6.77159 7.22841 6.68057 7.31943 6.49855 7.50145L2.33333 11.6667C1.78105 12.219 1.78105 13.1144 2.33333 13.6667C2.88562 14.219 3.78105 14.219 4.33333 13.6667L8.49855 9.50145C8.68057 9.31943 8.77159 9.22842 8.86326 9.18091C8.95923 9.13118 9.01661 9.1151 9.12445 9.10772C9.22746 9.10067 9.39051 9.14039 9.71661 9.21983C10.0211 9.29401 10.3393 9.33333 10.6667 9.33333C12.8758 9.33333 14.6667 7.54247 14.6667 5.33333C14.6667 4.74639 14.5403 4.18898 14.3132 3.68684L12.4209 5.57909C12.1569 5.8431 12.0249 5.9751 11.8727 6.02456C11.7388 6.06807 11.5946 6.06807 11.4607 6.02456C11.3084 5.9751 11.1764 5.8431 10.9124 5.57909L10.4209 5.08758Z"
        stroke="currentColor"
        strokeWidth="1.33333"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </ActionIcon>
  );
}

type Props = {
  videoMessages?: IMMessage[];
  controls?: ReactNode;
  headerControls?: ReactNode;
  progress: Progress;
  answer?: ReactNode;
  renderText: (text: string, streaming: boolean) => ReactNode;
  t: TranslateFn;
};

export const TurnProgress = memo(function TurnProgress({
  progress,
  answer,
  renderText,
  t,
  controls,
  headerControls,
  videoMessages = [],
}: Props) {
  const connected = useSyncExternalStore(subscribeIMConnection, imEventsConnected);
  const active = progressActive(progress);
  const videoTiming = videoProgressTiming(progress, videoMessages);
  const clockProgress = videoTiming?.progress ?? progress;
  const [disclosure, setDisclosure] = useState({ id: progress.id, active, open: active });
  if (disclosure.id !== progress.id || disclosure.active !== active) {
    setDisclosure({ id: progress.id, active, open: active });
  }
  const open = disclosure.id === progress.id && disclosure.active === active ? disclosure.open : active;
  const shell = useRef<HTMLElement>(null);
  const id = useId();
  const groups = useMemo(() => progressGroups(progress.items), [progress.items]);
  const [history, setHistory] = useState({ id: progress.id, expanded: false });
  if (history.id !== progress.id) setHistory({ id: progress.id, expanded: false });
  const historyExpanded = history.id === progress.id && history.expanded;
  const visibleGroupIndexes = useMemo(() => {
    const visible = new Set<number>();
    for (const kind of ["reasoning", "tool"] as const) {
      for (let index = groups.length - 1; index >= 0; index -= 1) {
        if (groups[index].kind === kind) {
          visible.add(index);
          break;
        }
      }
    }
    if (!visible.size) {
      for (let index = groups.length - 1; index >= 0; index -= 1) {
        if (groups[index].kind === "commentary") {
          visible.add(index);
          break;
        }
      }
    }
    groups.forEach((group, index) => {
      if (group.kind === "tool" && group.items.some((item) => item.tool && !terminalTool(item.tool.status))) {
        visible.add(index);
      }
    });
    return visible;
  }, [groups]);
  const hiddenGroupCount = groups.length - visibleGroupIndexes.size;
  const toolStatuses = useMemo(
    () => progress.items.flatMap(({ tool }) => (tool ? [progressToolStatus(tool.status, tool.exit_code)] : [])),
    [progress.items],
  );
  const toolCount = toolStatuses.length;
  const failedCount = toolStatuses.filter(failedProgressTool).length;
  const currentRetry =
    active && (progress.model_request?.state === "retrying" || progress.model_request?.state === "queued")
      ? progress.model_request
      : undefined;
  const hasRetryHistory = Boolean(progress.model_retries?.length || currentRetry);
  const hasProcess =
    groups.length > 0 || hasRetryHistory || active || videoTiming !== null || progress.status !== "succeeded";
  const [online, setOnline] = useState(() => typeof navigator === "undefined" || navigator.onLine);
  const running = progress.status === "running" && online && connected;
  const statusLabel =
    !active && videoTiming
      ? videoTiming.pending
        ? "videoGenerating"
        : videoTiming.failed
          ? "videoGenerationFailed"
          : progress.status === "succeeded"
            ? "progressTotalTime"
            : `progressStatus_${progress.status}`
      : `progressStatus_${active && (!online || !connected) ? "reconnecting" : progress.status}`;
  useEffect(() => {
    const update = () => setOnline(navigator.onLine);
    window.addEventListener("online", update);
    window.addEventListener("offline", update);
    return () => {
      window.removeEventListener("online", update);
      window.removeEventListener("offline", update);
    };
  }, []);
  const toggle = () => {
    setDisclosure({ id: progress.id, active, open: !open });
  };
  return (
    <section className={styles.shell} ref={shell} data-turn-id={progress.id}>
      {hasProcess ? (
        <>
          <div className={styles.header}>
            <Button
              variant="linkGray"
              size="sm"
              className={styles.heading}
              aria-expanded={open}
              aria-controls={id}
              data-scroll-anchor-toggle
              onClick={toggle}
            >
              <span className={styles.stepIcon} aria-hidden="true">
                <Clock3 size={PROCESS_ICON_SIZE} />
              </span>
              <span data-progress-shimmer={(running && (!open || groups.length === 0)) || undefined}>
                {t(statusLabel)}
              </span>
              {clockProgress.status !== "succeeded" ? <span aria-hidden="true">·</span> : null}
              <Elapsed progress={clockProgress} />
              {toolCount ? (
                <span className={styles.stepCount}>
                  <span aria-hidden="true">·</span>
                  {active
                    ? t("progressToolStepsActive", {
                        finished: toolStatuses.filter(terminalTool).length,
                        total: toolCount,
                      })
                    : t("progressToolSteps", { count: toolCount })}
                  {failedCount ? (
                    <span className={styles.failedCount}>{t("progressToolStepsFailed", { count: failedCount })}</span>
                  ) : null}
                </span>
              ) : null}
              <DisclosureIcon open={open} />
            </Button>
            {active && headerControls ? <div className={styles.headerControls}>{headerControls}</div> : null}
          </div>
          {open ? (
            <div id={id} className={styles.body} role="region" aria-label={t("progressDetails")}>
              <ModelRetryHistory retries={progress.model_retries} current={currentRetry} t={t} />
              {hiddenGroupCount > 0 ? (
                <Button
                  variant="linkColor"
                  size="sm"
                  className={styles.historyToggle}
                  aria-expanded={historyExpanded}
                  onClick={() => setHistory({ id: progress.id, expanded: !historyExpanded })}
                >
                  {historyExpanded ? t("progressShowLatest") : t("progressShowAll", { count: hiddenGroupCount })}
                </Button>
              ) : null}
              {groups.map((group, index) =>
                historyExpanded || visibleGroupIndexes.has(index) ? (
                  <Group
                    key={group.id}
                    group={group}
                    renderText={renderText}
                    t={t}
                    running={running}
                    streaming={progress.status === "running" && !answer && index === groups.length - 1}
                  />
                ) : null,
              )}
              {!groups.length && !answer && !hasRetryHistory ? (
                <p className={styles.waiting}>{t("progressStarting")}</p>
              ) : null}
            </div>
          ) : null}
        </>
      ) : null}
      {!open && currentRetry ? <ModelRetryStatus status={currentRetry} t={t} /> : null}
      <TurnFailure progress={progress} t={t} />
      {answer ? <div className={styles.answer}>{answer}</div> : null}
      {active ? controls : null}
    </section>
  );
});
function Elapsed({ progress }: { progress: Progress }) {
  const [now, setNow] = useState(() => Date.now());
  const active = progressActive(progress);
  useEffect(() => {
    if (!active) return;
    const interval = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(interval);
  }, [active]);
  return <span className={styles.elapsed}>{progressDuration(progress, now)}</span>;
}
const Group = memo(
  function Group({
    group,
    renderText,
    t,
    running,
    streaming,
  }: {
    group: ProgressGroup;
    renderText: Props["renderText"];
    t: TranslateFn;
    running: boolean;
    streaming: boolean;
  }) {
    if (group.kind === "commentary")
      return (
        <div className={styles.commentary} data-diagnostic-response-text>
          {renderText(group.items[0].text || "", streaming)}
        </div>
      );
    if (group.kind === "tool") {
      return (
        <ol className={styles.toolList} start={group.firstToolNumber} aria-label={t("progressToolList")}>
          {group.items.map((item, index) =>
            item.tool ? (
              <ToolRow key={item.id} tool={item.tool} number={group.firstToolNumber + index} t={t} running={running} />
            ) : null,
          )}
        </ol>
      );
    }
    return <ReasoningGroup group={group} renderText={renderText} t={t} streaming={streaming} running={running} />;
  },
  (previous, next) =>
    previous.running === next.running &&
    previous.streaming === next.streaming &&
    previous.t === next.t &&
    previous.renderText === next.renderText &&
    previous.group.kind === next.group.kind &&
    previous.group.firstToolNumber === next.group.firstToolNumber &&
    previous.group.items.length === next.group.items.length &&
    previous.group.items.every((item, index) => item === next.group.items[index]),
);

const REASONING_FOLLOW_THRESHOLD = 24;

function ReasoningGroup({
  group,
  renderText,
  t,
  streaming,
  running,
}: {
  group: ProgressGroup;
  renderText: Props["renderText"];
  t: TranslateFn;
  streaming: boolean;
  running: boolean;
}) {
  const [open, setOpen] = useState(true);
  const [following, setFollowing] = useState(true);
  const id = useId();
  const box = useRef<HTMLDivElement>(null);
  const contents = useRef<HTMLDivElement>(null);
  const readingPosition = useRef(0);
  const text = group.items.map((item) => item.text || "").join("\n\n");
  useLayoutEffect(() => {
    if (open && box.current) box.current.scrollTop = readingPosition.current;
  }, [open]);
  useLayoutEffect(() => {
    const element = box.current;
    if (!open || !element || !following) return;
    const follow = () => {
      element.scrollTop = element.scrollHeight;
    };
    follow();
    if (!streaming || !contents.current || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(follow);
    observer.observe(contents.current);
    return () => observer.disconnect();
  }, [text, open, streaming, following]);
  return (
    <div className={styles.group}>
      <div className={styles.reasoningHeader}>
        <Button
          variant="linkGray"
          size="sm"
          className={styles.summaryToggle}
          aria-expanded={open}
          aria-controls={open ? id : undefined}
          onClick={() => setOpen((current) => !current)}
        >
          <span className={styles.stepIcon} aria-hidden="true">
            <Brain size={PROCESS_ICON_SIZE} />
          </span>
          <span data-progress-shimmer={(streaming && running) || undefined}>
            {t(streaming ? "progressReasoningActive" : "progressReasoning")}
          </span>
          <DisclosureIcon open={open} />
        </Button>
        {open && streaming && !following ? (
          <Button
            variant="linkColor"
            size="sm"
            className={styles.summaryToggle}
            aria-controls={id}
            onClick={() => {
              const element = box.current;
              if (!element) return;
              element.focus({ preventScroll: true });
              element.scrollTop = element.scrollHeight;
              setFollowing(true);
            }}
          >
            <ArrowDown size={14} aria-hidden="true" />
            {t("progressReasoningJumpToLatest")}
          </Button>
        ) : null}
      </div>
      {open ? (
        <div
          id={id}
          ref={box}
          className={styles.reasoningBox}
          role="region"
          aria-label={t("progressReasoning")}
          tabIndex={0}
          onScroll={({ currentTarget }) => {
            readingPosition.current = currentTarget.scrollTop;
            setFollowing(
              currentTarget.scrollHeight - currentTarget.scrollTop - currentTarget.clientHeight <=
                REASONING_FOLLOW_THRESHOLD,
            );
          }}
        >
          <div ref={contents}>
            {group.items.map((item, index) => (
              <div key={item.id} className={styles.reasoningChunk}>
                {renderText(item.text || "", streaming && index === group.items.length - 1)}
              </div>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  );
}

export function StandaloneToolStep({ tool, t }: { tool: ProgressTool; t: TranslateFn }) {
  return (
    <div className={styles.shell}>
      <ol className={styles.standaloneStep} aria-label={t("progressToolList")}>
        <ToolRow tool={tool} number={1} t={t} />
      </ol>
    </div>
  );
}

const ToolRow = memo(function ToolRow({
  tool,
  number,
  t,
  running = true,
}: {
  tool: ProgressTool;
  number: number;
  t: TranslateFn;
  running?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const toggleLabels = { expand: t("messageLongExpand"), collapse: t("messageLongCollapse") };
  const input = tool.command || tool.input;
  const inputLabel = t(tool.command ? "progressCommand" : "progressInput");
  const outputLabel = t("progressOutput");
  const id = useId();
  const toolStatus = progressToolStatus(tool.status, tool.exit_code);
  const terminal = terminalTool(toolStatus);
  const failed = failedProgressTool(toolStatus);
  const label = t(`progressToolStatus_${toolStatus}`);
  const status = !toolStatus ? "" : label.startsWith("progressToolStatus_") ? t("progressToolStatus_running") : label;
  const summary = toolRowSummary(tool, t);
  const targetPath = typeof tool.target_path === "string" ? tool.target_path : "";
  const action = progressToolAction(tool);
  const Icon = toolIcon(action);
  const translatedAction = t(`progressAction_${action}`);
  const actionLabel = translatedAction.startsWith("progressAction_") ? t("progressAction_tool") : translatedAction;
  const duration = formatProgressToolDuration(tool.duration_ms, t);
  const durationLabel = duration ? t("progressToolDuration", { duration }) : "";
  const displaysMetadata = tool.exit_code != null || Boolean(tool.cwd);
  return (
    <li className={styles.tool} data-failed={failed || undefined}>
      <Button
        variant="linkGray"
        size="sm"
        className={styles.toolToggle}
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        aria-label={t("progressToolDetails", {
          number,
          summary: [actionLabel, summary, status, durationLabel].filter(Boolean).join(" · "),
        })}
        data-scroll-anchor-toggle
        onClick={() => {
          setOpen(!open);
        }}
      >
        <span className={styles.stepIcon} aria-hidden="true">
          <Icon size={PROCESS_ICON_SIZE} />
        </span>
        <span className={styles.stepSummary}>
          <span
            className={styles.toolAction}
            data-progress-shimmer={(running && Boolean(toolStatus) && !terminal) || undefined}
          >
            {actionLabel}
          </span>
          {summary ? (
            <span className={styles.toolTarget} title={targetPath || summary}>
              {summary}
            </span>
          ) : null}
          <DisclosureIcon open={open} />
        </span>
        <span className={styles.stepMeta}>
          {status && !succeededProgressTool(toolStatus) ? <span className={styles.toolStatus}>{status}</span> : null}
          {duration ? <span className={styles.toolDuration}>{duration}</span> : null}
        </span>
      </Button>
      {open ? (
        <div id={id} className={styles.toolDetails}>
          {targetPath ? (
            <div className={styles.detailSection}>
              <span className={styles.detailLabel}>{t("progressToolTarget")}</span>
              <ToolOutput label={t("progressToolTarget")} text={targetPath} toggleLabels={toggleLabels} />
            </div>
          ) : null}
          {input ? (
            <div className={styles.detailSection}>
              <span className={styles.detailLabel}>{inputLabel}</span>
              <ToolOutput label={inputLabel} text={input} toggleLabels={toggleLabels} />
            </div>
          ) : null}
          <div className={styles.detailSection}>
            <span className={styles.detailLabel}>{outputLabel}</span>
            {tool.output ? (
              <ToolOutput label={outputLabel} text={tool.output} toggleLabels={toggleLabels} />
            ) : (
              <p className={styles.emptyOutput}>
                {t(!toolStatus || terminal ? "progressNoOutput" : "progressWaitingOutput")}
              </p>
            )}
            {tool.truncated ? <small>{t("progressTruncated")}</small> : null}
          </div>
          {displaysMetadata ? (
            <div className={styles.toolMeta}>
              {tool.exit_code != null ? <span>{t("progressExitCode", { code: tool.exit_code })}</span> : null}
              {tool.cwd ? (
                <span className={styles.directory} title={tool.cwd}>
                  <ListActionIcon size={13} aria-hidden="true" />
                  <span>{t("progressDirectory", { path: tool.cwd })}</span>
                </span>
              ) : null}
            </div>
          ) : null}
        </div>
      ) : null}
    </li>
  );
});

function toolIcon(action: string) {
  switch (action) {
    case "read":
      return ReadActionIcon;
    case "search":
      return SearchActionIcon;
    case "list":
      return ListActionIcon;
    case "edit":
      return EditActionIcon;
    case "execute":
      return ExecuteActionIcon;
    case "web":
      return WebActionIcon;
    case "load":
      return LoadActionIcon;
    default:
      return ToolActionIcon;
  }
}
