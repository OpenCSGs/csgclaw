import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { changeScionTask, type ScionRemoteMember } from "@/api/scionRegistry";
import type { ScionIssue } from "@/api/scionRooms";
import { Button, Field, InlineError, Select, StatusBadge } from "@/components/ui";
import { useScionAgents } from "@/hooks/useScionAgents";
import type { TranslateFn } from "@/models/conversations";
import { scionAgentStatus, scionURL } from "@/models/scion";

const labels: Record<string, string> = {
  dispatching: "scionRemoteUnconfirmed",
  working: "scionRemoteWorking",
  delivering: "scionRemoteDelivering",
  failed: "scionRemoteFailed",
  cancelled: "scionRemoteCancelled",
  needs_attention: "scionRemoteAttention",
  review: "scionRemoteReview",
};

export function ScionRemoteTaskPanel({
  room,
  repository,
  issue,
  members,
  t,
  enabled,
}: {
  room: string;
  repository: string;
  issue: ScionIssue;
  members: ScionRemoteMember[];
  t: TranslateFn;
  enabled: boolean;
}) {
  const client = useQueryClient();
  const [memberID, setMemberID] = useState("");
  const [file, setFile] = useState("");
  const [confirm, setConfirm] = useState(false);
  const task = issue.remote_task;
  const active = task && ["working", "dispatching", "delivering"].includes(task.state);
  const paths = issue.scope_paths ?? [];
  const target = paths.length === 1 ? paths[0] : file;
  const ready =
    enabled &&
    !active &&
    issue.state === "open" &&
    issue.board_lane === "ready" &&
    !issue.claim &&
    !issue.assignees?.length &&
    !issue.workspace_commit &&
    !issue.submission &&
    members.length > 0;
  const registry = useScionAgents(repository, ready);
  const options = members.map((member) => {
    const agent = registry.data?.agents.find((a) => a.agent_id === member.agent_id);
    return {
      value: member.id,
      label: member.name + " · " + t(agent ? scionAgentStatus(agent) : "scionRemoteIneligible"),
      disabled: !agent || scionAgentStatus(agent) !== "scionAvailable",
    };
  });
  const mutation = useMutation({
    mutationFn: (operation: "dispatch" | "cancel") =>
      changeScionTask(
        room,
        issue.number,
        operation === "cancel"
          ? { operation }
          : { operation, member_id: memberID, path: target, epic: issue.parent_number },
      ),
    onSettled: async () => {
      setConfirm(false);
      await Promise.all(
        ["scion-issue", "scion-graph", "scion-board"].map((key) => client.invalidateQueries({ queryKey: [key, room] })),
      );
    },
  });
  return (
    <section className="grid gap-2" aria-label={t("scionRemoteDispatch")}>
      {task && (
        <div className="flex items-center flex-wrap gap-2">
          <StatusBadge>{t(labels[task.state] ?? "scionRemoteAttention", { number: task.review ?? 0 })}</StatusBadge>
          <span>{members.find((m) => m.id === task.member_id)?.name ?? task.member_id}</span>
          {task.review && (
            <a href={scionURL(repository) + "/reviews/" + task.review} target="_blank" rel="noreferrer">
              {t("scionRemoteReviewLink")}
            </a>
          )}
          {task.task_id && (
            <a
              href={"https://scion.opencsg.com/agents/tasks/" + encodeURIComponent(task.task_id)}
              target="_blank"
              rel="noreferrer"
            >
              {task.task_id}
            </a>
          )}
        </div>
      )}
      {active && enabled && (
        <div className="flex flex-wrap items-center gap-2">
          {confirm && <span>{t("scionRemoteCancelHint")}</span>}
          {confirm && (
            <Button size="sm" disabled={mutation.isPending} onClick={() => setConfirm(false)}>
              {t("cancel")}
            </Button>
          )}
          <Button
            size="sm"
            variant="outlineDanger"
            loading={mutation.isPending}
            onClick={() => (confirm ? mutation.mutate("cancel") : setConfirm(true))}
          >
            {t(confirm ? "confirm" : "scionRemoteCancel")}
          </Button>
        </div>
      )}
      {ready && paths.length > 0 && (
        <>
          <Field label={t("scionRemoteSelection")}>
            <Select
              size="sm"
              value={memberID}
              options={options}
              onValueChange={setMemberID}
              placeholder={t("scionRemoteSelection")}
              disabled={mutation.isPending || registry.isFetching}
            />
          </Field>
          <Field label={t("scionRemotePath")}>
            <Select
              size="sm"
              value={target}
              options={paths.map((value) => ({ value, label: value }))}
              disabled={paths.length === 1 || mutation.isPending}
              onValueChange={setFile}
            />
          </Field>
          <small>{t("scionRemoteTaskHint")}</small>
          <Button
            variant="primary"
            size="sm"
            disabled={!target || !options.some((o) => o.value === memberID && !o.disabled)}
            loading={mutation.isPending}
            onClick={() => mutation.mutate("dispatch")}
          >
            {t("scionRemoteDispatch")}
          </Button>
        </>
      )}
      {ready && !paths.length && <small>{t("scionRemoteScopeMissing")}</small>}
      {registry.isError && <InlineError>{t("scionRegistryFailed")}</InlineError>}
      {mutation.isError && <InlineError>{t("scionRemoteTaskFailed")}</InlineError>}
    </section>
  );
}
