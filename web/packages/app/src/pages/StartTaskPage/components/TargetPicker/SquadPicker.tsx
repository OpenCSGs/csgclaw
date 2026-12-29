import { ScionRepositoryPicker } from "@/components/business/TaskConfigurationToolbar/ScionRepositoryPicker";
import { useScionAgents } from "@/hooks/useScionAgents";
import { scionAgentStatus, scionCloudAgent, matchesScionAgent } from "@/models/scion";
import { useRef, useState, type ReactNode } from "react";
import { ArrowLeft } from "lucide-react";
import { CloudBadge } from "@/components/business/CloudBadge";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import { Button, Checkbox, Field, IconButton, InlineError, Select, TextInput, Tooltip } from "@/components/ui";
import { agentRoleLabel } from "@/models/agents";
import { isComposerKeyboardEventComposing } from "@/models/composer";
import { localizeAPIError } from "@/shared/i18n";
import { classNames } from "@/shared/lib/classNames";
import type { LocalAgent, TargetPickerProps } from "./TargetPicker";
import styles from "./TargetPicker.module.css";

type Props = Pick<TargetPickerProps, "onCreateTeam" | "onChange" | "teamActionBusy" | "t"> & {
  agents: LocalAgent[];
  visibleAgents: LocalAgent[];
  initialMembers: string[];
  initialLeader: string;
  repository?: string;
  query: string;
  onBack: () => void;
  naming: boolean;
  onNamingChange: (next: boolean) => void;
  children: ReactNode;
};

export function SquadPicker({
  agents,
  visibleAgents,
  initialMembers,
  initialLeader,
  repository,
  query,
  onBack,
  naming,
  onNamingChange,
  onChange,
  onCreateTeam,
  teamActionBusy,
  t,
  children,
}: Props) {
  const [draft, setDraft] = useState(initialMembers);
  const [leaderID, setLeaderID] = useState(initialLeader);
  const [name, setName] = useState("");
  const [error, setError] = useState<unknown>();
  const [saving, setSaving] = useState(false);
  const formRef = useRef<HTMLFormElement>(null);
  const [selectedRepo, setSelectedRepo] = useState(repository || "");
  const remote = useScionAgents(selectedRepo, Boolean(selectedRepo));
  const remoteAgents = selectedRepo ? (remote.data?.agents ?? []).map(scionCloudAgent) : [];
  const candidates = [
    ...visibleAgents,
    ...remoteAgents.filter((item) => item.scion && matchesScionAgent(item.scion, query)),
  ];
  const locals = agents.filter((item) => draft.includes(item.id));
  const selected = [...locals, ...remoteAgents.filter((item) => draft.includes(item.id))];
  const members = selected.map((item) => item.id);
  const leader = locals.find((item) => item.id === leaderID);
  const hasRemote = draft.some((id) => id.startsWith("scion_remote:"));
  const missingMembers = members.length !== draft.length && !(hasRemote && remote.isPending);
  const canStart = Boolean(leader && members.length >= 2 && !missingMembers && (!hasRemote || remote.isSuccess));
  const canSave = Boolean(canStart && !hasRemote && name.trim() && !saving && !teamActionBusy);

  async function save() {
    if (!canSave) return;
    setSaving(true);
    setError(undefined);
    try {
      const created = await onCreateTeam({
        title: name.trim(),
        lead_agent_id: leaderID,
        member_agent_ids: members,
      });
      // A late response must not change the target after the picker was dismissed.
      if (!formRef.current) return;
      if (created?.id) onChange({ kind: "team", id: created.id }, created, selectedRepo);
      else setError(new Error());
    } catch (cause) {
      setError(cause);
    } finally {
      setSaving(false);
    }
  }

  function changeRepository(repo: string) {
    if (repo !== selectedRepo) setDraft((current) => current.filter((id) => !id.startsWith("scion_remote:")));
    setSelectedRepo(repo);
  }

  const leaderPicker = (
    <div className={styles.squadLeaderRow}>
      <span>{t("scionLeader")}</span>
      <Select
        size="sm"
        value={leader?.id ?? ""}
        disabled={saving || !locals.length}
        onValueChange={setLeaderID}
        options={locals.map((item) => ({ value: item.id, label: item.name }))}
        placeholder={t("iaSquadLocalLeader")}
        triggerClassName={styles.squadLeaderSelect}
        triggerProps={{ "aria-label": t("scionLeader"), title: leader?.name }}
      />
    </div>
  );

  return (
    <>
      <div className={styles.squadHead}>
        <IconButton
          variant="tertiaryGray"
          size="sm"
          icon={<ArrowLeft size={15} />}
          label={t("iaSquadBack")}
          disabled={saving}
          onClick={onBack}
        />
        <strong>{t("iaSquadEntry")}</strong>
        {!naming && (
          <ScionRepositoryPicker
            compact
            value={selectedRepo}
            onBack={() => changeRepository("")}
            onChange={changeRepository}
            disabled={saving}
            t={t}
          />
        )}
      </div>
      {children}
      <div className={styles.list}>
        <ul className={styles.items}>
          {candidates.map((item) => {
            const { id, name, avatar } = item;
            const scion = "scion" in item ? item.scion : undefined;
            const isLeader = id === leader?.id;
            return (
              <li key={id}>
                <label className={classNames(styles.row, styles.squadRow)} title={scion?.canonical_name ?? name}>
                  <Checkbox
                    checked={draft.includes(id)}
                    disabled={saving || isLeader}
                    aria-label={scion && agents.some((item) => item.name === name) ? name + " · Scion" : name}
                    onCheckedChange={(checked) => {
                      setError(undefined);
                      if (checked && !leader && !scion) setLeaderID(id);
                      setDraft((current) => {
                        const available = missingMembers && !remote.isError ? members : current;
                        return checked ? [...available, id] : available.filter((value) => value !== id);
                      });
                    }}
                  />
                  <span className={classNames("iaAvatarFrame", styles.rowIcon)} aria-hidden="true">
                    <AgentAvatarContent avatar={avatar} fallback={name.slice(0, 1)} />
                  </span>
                  <span className={styles.squadBody}>
                    <span className={styles.squadName}>
                      <span className={styles.rowName}>{name}</span>
                      {scion && <CloudBadge label="Scion" />}
                    </span>
                    <span className={styles.squadMeta}>{scion ? scion.canonical_name : t("iaSquadLocal")}</span>
                  </span>
                  {isLeader ? (
                    <span className={classNames(styles.rowBadge, styles.squadLeaderBadge)}>{t("scionLeader")}</span>
                  ) : scion ? (
                    <span className={styles.rowBadge}>{t(scionAgentStatus(scion))}</span>
                  ) : "agent" in item ? (
                    <span className={styles.rowBadge}>{agentRoleLabel(item.agent, t)}</span>
                  ) : null}
                </label>
              </li>
            );
          })}
        </ul>
        {missingMembers && !remote.isError && <InlineError role="alert">{t("iaSquadMembersMissing")}</InlineError>}
        {selectedRepo && remote.isError ? (
          <InlineError>{t("scionRegistryFailed")}</InlineError>
        ) : selectedRepo && remote.isPending ? (
          <p role="status">{t("loading")}</p>
        ) : selectedRepo && !remoteAgents.length && !query ? (
          <p className={styles.empty}>{t("scionRegistryEmpty")}</p>
        ) : !candidates.length ? (
          <p className={styles.empty}>{t("iaTargetEmpty")}</p>
        ) : null}
      </div>
      {naming ? (
        <form
          className={styles.squadFooter}
          ref={formRef}
          onSubmit={(event) => {
            event.preventDefault();
            void save();
          }}
        >
          {leaderPicker}
          <Field className={styles.teamName} label={t("teamNameLabel")} required>
            <TextInput
              autoFocus
              size="sm"
              placeholder={t("iaSquadTeamName")}
              value={name}
              required
              disabled={saving}
              onChange={(event) => {
                setName(event.currentTarget.value);
                setError(undefined);
              }}
              onKeyDown={(event) => {
                if (event.key === "Enter" && isComposerKeyboardEventComposing(event)) event.preventDefault();
              }}
            />
          </Field>
          {!canStart ? <InlineError role="alert">{t("iaSquadMembersMissing")}</InlineError> : null}
          {error ? <InlineError role="alert">{localizeAPIError(error, t, t("teamActionFailed"))}</InlineError> : null}
          <div className={styles.squadActions}>
            <Button
              type="button"
              variant="secondaryGray"
              size="sm"
              disabled={saving}
              onClick={() => onNamingChange(false)}
            >
              {t("cancel")}
            </Button>
            <Button
              type="submit"
              size="sm"
              variant="primary"
              disabled={!canSave}
              loading={saving}
              loadingLabel={t("teamSaving")}
            >
              {t("save")}
            </Button>
          </div>
        </form>
      ) : (
        <div className={styles.squadFooter}>
          <div className={styles.squadSummary} role="status">
            {t("iaSquadSelected", { count: members.length })}
            <span className={styles.squadAvatars}>
              {selected.slice(0, 6).map(({ id, name, avatar }) => (
                <Tooltip key={id} content={name}>
                  <span className={classNames("iaAvatarFrame", styles.squadAvatar)} role="img" aria-label={name}>
                    <AgentAvatarContent avatar={avatar} fallback={name.slice(0, 1)} />
                  </span>
                </Tooltip>
              ))}
              {selected.length > 6 ? <span className={styles.squadMore}>+{selected.length - 6}</span> : null}
            </span>
            {members.length < 2 && <span>{t("iaSquadEmpty")}</span>}
          </div>
          {leaderPicker}
          <div className={styles.squadActions}>
            <Button
              variant="secondaryGray"
              size="sm"
              disabled={!canStart || teamActionBusy || hasRemote}
              title={hasRemote ? t("iaSquadLocalOnly") : undefined}
              onClick={() => {
                setError(undefined);
                onNamingChange(true);
              }}
            >
              {t("iaSquadSaveTeam")}
            </Button>
            <Button
              variant="primary"
              size="sm"
              disabled={!canStart}
              title={members.length < 2 ? t("iaSquadEmpty") : undefined}
              onClick={() => onChange({ kind: "squad", members, leader: leaderID }, undefined, selectedRepo)}
            >
              {t("iaSquadStart")}
            </Button>
          </div>
        </div>
      )}
    </>
  );
}
