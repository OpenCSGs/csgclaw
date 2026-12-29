import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { changeScionMember } from "@/api/scionRegistry";
import { useScionAgents } from "@/hooks/useScionAgents";
import { Button, Combobox, InlineError } from "@/components/ui";
import type { IMConversation, TranslateFn } from "@/models/conversations";
import { scionAgentName, scionAgentStatus } from "@/models/scion";
import styles from "./RoomMembersPanel.module.css";

export function ScionRemoteMembers({ room, t }: { room: IMConversation; t: TranslateFn }) {
  const registry = useScionAgents(room.scion_repository);
  const [selected, setSelected] = useState("");
  const members = room.scion_remote_members ?? [];
  const available = registry.data?.agents ?? [];
  const replied = new Set(room.messages.map((message) => message.client_message_id));
  const pending = new Set(
    room.messages
      .filter((message) => !replied.has("relay-reply:" + message.id))
      .map((message) => message.metadata?.scion_chat_target),
  );
  const candidates = available.filter((a) => !members.some((m) => m.agent_id === a.agent_id));
  const change = useMutation({
    mutationFn: ({ id, remove }: { id: string; remove: boolean }) => changeScionMember(room.id, id, remove),
    onSuccess: () => setSelected(""),
  });
  return (
    <section className={styles.section} aria-label={t("scionRemote")}>
      <h3>{t("scionRemote")}</h3>
      {members.length > 0 && <p className={styles.hint}>{t("scionRemoteMentionHint")}</p>}
      <div className={styles.memberList}>
        {members.map((member) => {
          const agent = available.find((a) => a.agent_id === member.agent_id);
          const busy =
            pending.has(member.agent_id) ||
            Object.values(room.scion_remote_tasks ?? {}).some(
              (task) => task.member_id === member.id && ["working", "dispatching", "delivering"].includes(task.state),
            );
          return (
            <div className={styles.memberRow} key={member.id}>
              <span className={styles.memberCopy}>
                <strong>{member.name}</strong>
                <small>
                  {member.created_by} · {agent ? t(scionAgentStatus(agent)) : t("scionRemoteIneligible")}
                </small>
              </span>
              <Button
                size="sm"
                variant="secondaryGray"
                disabled={busy || change.isPending}
                onClick={() => change.mutate({ id: member.agent_id, remove: true })}
              >
                {t("scionRemoteRemove")}
              </Button>
            </div>
          );
        })}
      </div>
      {registry.isError ? (
        <InlineError>{t("scionRegistryFailed")}</InlineError>
      ) : (
        <>
          <Combobox
            value={selected}
            placeholder={t("scionRemoteSelection")}
            triggerProps={{ "aria-label": t("scionRemoteSelection") }}
            searchPlaceholder={t("agentPlazaSearch")}
            emptyLabel={t("scionRegistryEmpty")}
            loading={registry.isPending}
            disabled={change.isPending}
            options={candidates.map((agent) => ({
              value: agent.agent_id,
              label: scionAgentName(agent),
              description: agent.created_by + " · " + t(scionAgentStatus(agent)) + " · Scion",
            }))}
            onValueChange={setSelected}
          />
          <Button
            size="sm"
            variant="primary"
            disabled={!selected}
            loading={change.isPending}
            onClick={() => change.mutate({ id: selected, remove: false })}
          >
            {t("scionRemoteAdd")}
          </Button>
        </>
      )}
      {change.isError && <InlineError>{t("scionRemoteTaskFailed")}</InlineError>}
    </section>
  );
}
