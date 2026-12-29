import { useState } from "react";
import { ScionFavorite, ScionProfile, ScionProfileDialog } from "@/components/business/ScionProfile";
import { apiErrorCode } from "@/api/client";
import type { ScionRegistryAgent } from "@/api/scionRegistry";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import { Button, InlineError, StatusBadge } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { scionAgentAvatar, scionAgentName, scionAgentStatus } from "@/models/scion";
import gridStyles from "../AgentDiscoveryGrid.module.css";
import styles from "./AgentPlaza.module.css";

export function ScionPlaza({
  agents,
  t,
  error,
  retry,
}: {
  agents: ScionRegistryAgent[];
  t: TranslateFn;
  error: unknown;
  retry: () => void;
}) {
  const [preview, setPreview] = useState("");
  const selected = agents.find((a) => a.agent_id === preview);
  if (error)
    return (
      <div className="flex items-center gap-2">
        <InlineError>
          {t(apiErrorCode(error) === "scion_account_required" ? "scionLoginHint" : "scionRegistryFailed")}
        </InlineError>
        <Button size="sm" onClick={retry}>
          {t("retry")}
        </Button>
      </div>
    );
  if (!agents.length) return null;
  return (
    <section className={styles.section} aria-label={t("scionRemote")}>
      <h2>
        {t("scionRemote")}
        <StatusBadge kind="tag">{agents.length}</StatusBadge>
      </h2>
      <div className={gridStyles.grid}>
        {agents.map((agent) => {
          const name = scionAgentName(agent);
          const status = scionAgentStatus(agent);
          const scope = agent.repo_scope_policy;
          return (
            <article key={agent.agent_id} className={styles.card}>
              <header>
                <span className={styles.avatar}>
                  <AgentAvatarContent
                    avatar={scionAgentAvatar(agent.agent_id, agent.avatar)}
                    fallback={name.slice(0, 1)}
                  />
                </span>
                <div className={styles.identity}>
                  <h2>
                    <button
                      type="button"
                      className={styles.cardPreview}
                      aria-haspopup="dialog"
                      onClick={() => setPreview(agent.agent_id)}
                    >
                      <span className={styles.cardTitle}>{name}</span>
                    </button>
                  </h2>
                  <span className={styles.cardTitle} title={agent.namespace}>
                    {agent.created_by} · {agent.namespace}
                  </span>
                </div>
                <StatusBadge tone={status === "scionAvailable" ? "positive" : "neutral"}>{t(status)}</StatusBadge>
              </header>
              <div className={styles.tags}>
                <StatusBadge kind="tag">CSGScion</StatusBadge>
                {agent.local_id && <StatusBadge kind="tag">CSGClaw</StatusBadge>}
                <StatusBadge kind="tag">
                  {scope.mode === "selected_repos"
                    ? t("scionRemoteRepoCount", { count: scope.repos?.length ?? 0 })
                    : t(scope.mode === "namespace_all" ? "scionScopeAll" : "scionScopeNone")}
                </StatusBadge>
                <StatusBadge kind="tag">{t("scionSlots", { count: agent.capacity.schedulable_slots })}</StatusBadge>
              </div>
              <p className={styles.description}>
                <span className={styles.descriptionPreview}>{agent.description}</span>
              </p>
              <footer>
                <Button size="sm" onClick={() => setPreview(agent.agent_id)}>
                  {t("scionRemoteDetails")}
                </Button>
                <ScionFavorite agent={agent} t={t} />
              </footer>
            </article>
          );
        })}
      </div>
      <ScionProfileDialog open={!!selected} onClose={() => setPreview("")} t={t}>
        {selected && <ScionProfile agent={selected} t={t} />}
      </ScionProfileDialog>
    </section>
  );
}
