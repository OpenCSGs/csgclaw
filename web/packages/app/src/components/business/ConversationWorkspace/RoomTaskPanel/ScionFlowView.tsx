import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ShieldCheck } from "lucide-react";
import { approveFlowStage, roomFlow, scionBrowse, type ScionIssue } from "@/api/scionRooms";
import { Button, InlineError } from "@/components/ui";
import { ScionFlowGraph } from "@/components/business/ScionFlowGraph";
import type { IMConversation, IMUser, TranslateFn } from "@/models/conversations";
import { flowProgress, type CollaborationFlow, type FlowStage } from "@/models/scionFlow";
import { scionURL } from "@/models/scion";
import { ScionIssueDetail } from "./ScionIssueDetail";
import styles from "./ScionPlan.module.css";

function Deliverable({ room, stage, t }: { room: string; stage: FlowStage; t: TranslateFn }) {
  const [open, setOpen] = useState(false);
  const data = useQuery({
    queryKey: ["scion-browse", room, stage.commit, stage.path, "read"],
    queryFn: ({ signal }) => scionBrowse(room, stage.commit ?? "", stage.path ?? "", "read", signal),
    enabled: open && !!stage.commit && !!stage.path,
    retry: false,
    gcTime: 0,
  });
  return (
    <>
      <Button variant="tertiaryColor" size="sm" aria-expanded={open} onClick={() => setOpen(!open)}>
        {t(open ? "flowHideDelivery" : "flowViewDelivery")}
      </Button>
      {open &&
        (data.isError ? (
          <p role="alert">{t("scionFailed")}</p>
        ) : data.isLoading ? (
          <p role="status">{t("scionWorking")}</p>
        ) : data.data?.binary || data.data?.content == null ? (
          <p>{t("scionBinary")}</p>
        ) : (
          <>
            {data.data.truncated && <p>{t("scionTruncated")}</p>}
            <pre>{data.data.content}</pre>
          </>
        ))}
    </>
  );
}

function ReviewCard({
  room,
  stage,
  t,
  onApprove,
  onInspect,
  pending,
  failed,
}: {
  room: string;
  stage: FlowStage;
  t: TranslateFn;
  onApprove: () => void;
  onInspect?: (trigger: HTMLButtonElement) => void;
  pending: boolean;
  failed: boolean;
}) {
  return (
    <article className={styles.node} aria-label={stage.title}>
      <div className={styles.row}>
        <strong>{stage.title}</strong>
        <span className={styles.meta}>{stage.owner_name || stage.owner}</span>
      </div>
      <p className={styles.meta}>{t("flowReviewHint")}</p>
      <Deliverable room={room} stage={stage} t={t} />
      {failed && <InlineError role="alert">{t("flowApproveFailed")}</InlineError>}
      <div className={styles.actions}>
        <Button size="sm" variant="primary" disabled={pending} onClick={onApprove}>
          <ShieldCheck size={15} aria-hidden="true" />
          {t(pending ? "flowApproving" : "flowApprove")}
        </Button>
        {onInspect && stage.issue ? (
          <Button size="sm" variant="secondaryGray" onClick={(event) => onInspect(event.currentTarget)}>
            {t("flowInspectIssue", { number: stage.issue })}
          </Button>
        ) : null}
      </div>
    </article>
  );
}

export function ScionFlowView({
  room,
  t,
  mentionableAgents = [],
}: {
  room: IMConversation;
  t: TranslateFn;
  mentionableAgents?: IMUser[];
}) {
  const client = useQueryClient();
  const queryKey = ["scion-flow", room.id];
  const [selection, setSelection] = useState<{ stage: FlowStage; trigger: HTMLButtonElement }>();
  const flow = useQuery({
    queryKey,
    queryFn: ({ signal }) => roomFlow(room.id, signal),
    initialData: room.flow,
    staleTime: 0,
    retry: false,
    refetchInterval: 8000,
  });
  useEffect(() => {
    if (room.flow) client.setQueryData<CollaborationFlow>(queryKey, room.flow);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [client, room.id, room.flow]);
  const approve = useMutation({
    mutationFn: (stage: string) => approveFlowStage(room.id, stage),
    retry: false,
    onSuccess: (next) => client.setQueryData<CollaborationFlow>(queryKey, next),
    onError: () => void flow.refetch(),
  });
  const stages = flow.data?.stages ?? [];
  const { done, total } = flowProgress(stages);
  const reviewing = stages.filter((stage) => stage.status === "review");
  const url = scionURL(room.scion_repository ?? "");
  if (flow.isError && !flow.data) {
    return (
      <div className={styles.plan}>
        <p role="alert">{t("flowLoadFailed")}</p>
      </div>
    );
  }
  const issue: ScionIssue | undefined = selection && {
    number: selection.stage.issue ?? 0,
    title: selection.stage.title,
    state: "open",
    board_lane: "",
    layer: 0,
    critical: false,
  };
  return (
    <div className={styles.plan}>
      <div className={styles.summary}>
        <div className={styles.row}>
          <strong>{t("flowProgress", { count: done, total })}</strong>
          <span className={styles.meta}>{t(flow.data?.kind === "pyramid" ? "flowPyramid" : "flowLinear")}</span>
        </div>
        <progress className={styles.progress} max={total} value={done} aria-label={t("flowTitle")} />
      </div>
      <ScionFlowGraph
        stages={stages}
        t={t}
        label={t("flowTitle")}
        onSelect={(stage, trigger) => setSelection({ stage, trigger })}
      />
      {reviewing.length > 0 && (
        <section className={styles.group} aria-label={t("flowAwaitingYou")}>
          <h3>{t("flowAwaitingYou")}</h3>
          {reviewing.map((stage) => (
            <ReviewCard
              key={stage.id}
              room={room.id}
              stage={stage}
              t={t}
              pending={approve.isPending && approve.variables === stage.id}
              failed={approve.isError && approve.variables === stage.id}
              onApprove={() => approve.mutate(stage.id)}
              onInspect={stage.issue ? (trigger) => setSelection({ stage, trigger }) : undefined}
            />
          ))}
        </section>
      )}

      {selection && issue?.number ? (
        <ScionIssueDetail
          room={room.id}
          repository={room.scion_repository ?? ""}
          trigger={selection.trigger}
          issue={issue}
          flow={flow.data}
          url={url}
          agents={mentionableAgents}
          canComment={!room.archived}
          t={t}
          onClose={() => setSelection(undefined)}
        />
      ) : null}
    </div>
  );
}
