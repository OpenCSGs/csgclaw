import { useState } from "react";
import { useIsFetching, useQuery, useQueryClient } from "@tanstack/react-query";
import { ScionHeader } from "@/components/business/ChatSidePanel/ScionHeader";
import { Search } from "lucide-react";
import { SegmentedControl, TextInput } from "@/components/ui";
import { scionBoard, scionGraph } from "@/api/scionRooms";
import { isActiveScionAgent, scionURL } from "@/models/scion";
import {
  RoomTypes,
  usesUnreadNotifications,
  type TranslateFn,
  type IMConversation,
  type IMUser,
  type UsersById,
} from "@/models/conversations";
import type { WorkspaceTask } from "@/models/tasks";
import { ScionPlan } from "./ScionPlan";
import { ScionFlowView } from "./ScionFlowView";
import { ScionIssueBrowser } from "./ScionIssueBrowser";
import styles from "./ScionPlan.module.css";
import panel from "./RoomTaskPanel.module.css";

type Props = {
  usersById?: UsersById;
  currentUserID?: string;
  room: IMConversation;
  tasks: readonly WorkspaceTask[];
  t: TranslateFn;
  onRefresh: () => void;
  loading: boolean;
  refreshing: boolean;
  error: string;
};
export function ScionTasks({ room, tasks, t, onRefresh, loading, refreshing, error, usersById, currentUserID }: Props) {
  const mentionableAgents =
    room.type === "on_demand"
      ? []
      : room.members
          .map((id) => usersById?.get(id))
          .filter((user): user is IMUser => Boolean(user && user.id !== currentUserID && isActiveScionAgent(user)));
  const scionRoom = room.type === RoomTypes.scion && !room.is_direct;
  const [view, setView] = useState<"flow" | "plan" | "repo">(room.flow ? "flow" : scionRoom ? "repo" : "plan");
  const [search, setSearch] = useState("");
  const flowView = view === "flow" && !!room.flow;
  const repoView = view === "repo" || (scionRoom && !flowView);
  const client = useQueryClient();
  const flowFetching = useIsFetching({ queryKey: ["scion-flow", room.id] }) > 0;
  const managed = !room.is_direct && !usesUnreadNotifications(room);
  const graph = useQuery({
    queryKey: ["scion-graph", room.id, repoView],
    queryFn: async ({ signal }) =>
      repoView
        ? scionGraph(room.id, signal)
        : { nodes: await scionBoard(room.id, signal), edges: [], truncated: false },
    enabled: !flowView && (repoView || !managed),
    retry: false,
    refetchInterval: 15000,
  });
  const nodes = graph.data?.nodes ?? [];
  const repo = room.scion_repository ?? "";
  const url = scionURL(repo);
  return (
    <>
      <ScionHeader
        repo={repo}
        href={url + "/issues"}
        t={t}
        busy={flowView ? flowFetching : repoView || !managed ? graph.isFetching : loading || refreshing}
        onRefresh={() => {
          if (flowView) {
            void client.invalidateQueries({ queryKey: ["scion-flow", room.id] });
            void client.invalidateQueries({ queryKey: ["scion-issue", room.id] });
          } else if (repoView || !managed) {
            void graph.refetch();
            void client.invalidateQueries({ queryKey: ["scion-issue", room.id] });
          } else {
            onRefresh();
            void client.invalidateQueries({ queryKey: ["scion-board", room.id] });
          }
        }}
      />
      <div className={styles.switcher}>
        {(!scionRoom || room.flow) && (
          <SegmentedControl
            size="sm"
            label={t("scionTasks")}
            value={flowView ? "flow" : repoView ? "repo" : "plan"}
            onChange={(v) => setView(v === "repo" ? "repo" : v === "flow" ? "flow" : "plan")}
            options={[
              ...(room.flow ? [{ value: "flow", label: t("flowTab") }] : []),
              ...(!scionRoom ? [{ value: "plan", label: t("scionRoomPlan") }] : []),
              { value: "repo", label: t("scionIssues") },
            ]}
          />
        )}
        {!flowView && (repoView || !managed) && (
          <div className={styles.issueSearch}>
            <Search size={15} aria-hidden="true" />
            <TextInput
              size="sm"
              value={search}
              aria-label={t("scionIssueSearch")}
              placeholder={t("scionIssueSearch")}
              onChange={(event) => setSearch(event.target.value)}
            />
          </div>
        )}
      </div>
      {flowView ? (
        <ScionFlowView room={room} t={t} mentionableAgents={mentionableAgents} />
      ) : repoView || !managed ? (
        <div className={styles.plan} key={String(repoView)}>
          {graph.isError ? (
            <p role="alert">{t("scionFailed")}</p>
          ) : graph.isLoading ? (
            <p role="status">{t("scionWorking")}</p>
          ) : !nodes.length ? (
            <p className={styles.empty}>{t(repoView ? "scionNoIssues" : "scionNoRoom")}</p>
          ) : null}
          {graph.data?.truncated && (
            <a href={url + "/issues"} target="_blank" rel="noreferrer">
              {t("scionPartial")}
            </a>
          )}
          {nodes.length > 0 && (
            <ScionIssueBrowser
              search={search}
              room={room}
              nodes={nodes}
              edges={graph.data?.edges}
              url={url}
              t={t}
              mentionableAgents={mentionableAgents}
            />
          )}
        </div>
      ) : loading ? (
        <p role="status" className={panel.message}>
          {t("roomPlanLoading")}
        </p>
      ) : error ? (
        <p role="alert" className={panel.message}>
          {t("roomPlanLoadFailed")} {error}
        </p>
      ) : (
        <ScionPlan room={room} tasks={tasks} t={t} />
      )}
    </>
  );
}
