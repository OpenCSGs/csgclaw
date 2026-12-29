import { ScionRepositoryPicker } from "@/components/business/TaskConfigurationToolbar/ScionRepositoryPicker";
import { useScionAgents } from "@/hooks/useScionAgents";
import { scionAgentStatus, scionAgentName, matchesScionAgent } from "@/models/scion";
import { useRef, useState, type ReactNode } from "react";
import { ArrowLeft, Check } from "lucide-react";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import { Button, Checkbox, Field, IconButton, InlineError, TextInput, Tooltip } from "@/components/ui";
import { isManagerAgent } from "@/models/agents";
import { isComposerKeyboardEventComposing } from "@/models/composer";
import { localizeAPIError } from "@/shared/i18n";
import { classNames } from "@/shared/lib/classNames";
import type { LocalAgent, TargetPickerProps } from "./TargetPicker";
import styles from "./TargetPicker.module.css";

type Props = Pick<TargetPickerProps, "onCreateTeam" | "onChange" | "teamActionBusy" | "t"> & {
  manager: LocalAgent;
  agents: LocalAgent[];
  visibleAgents: LocalAgent[];
  initialMembers: string[];
  repository?: string;
  query: string;
  onBack: () => void;
  naming: boolean;
  onNamingChange: (next: boolean) => void;
  children: ReactNode;
};

export function SquadPicker({
  manager,
  agents,
  visibleAgents,
  initialMembers,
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
  const [name, setName] = useState("");
  const [error, setError] = useState<unknown>();
  const [saving, setSaving] = useState(false);
  const formRef = useRef<HTMLFormElement>(null);
  const candidates = visibleAgents.filter((item) => !isManagerAgent(item.agent));
  const selected = agents.filter((item) => !isManagerAgent(item.agent) && draft.includes(item.id));
  const [selectedRepo, setSelectedRepo] = useState(repository || "");
  const [chooseRepo, setChooseRepo] = useState(false);
  const remote = useScionAgents(selectedRepo, Boolean(selectedRepo));
  const candidatesRemote = (remote.data?.agents ?? []).filter((a) => matchesScionAgent(a, query));
  const remoteIDs = draft.filter((id) => id.startsWith("scion_remote:"));
  const members = [...selected.map((item) => item.id), ...remoteIDs];
  const canSave = Boolean(members.length && name.trim() && !saving && !teamActionBusy);

  async function save() {
    if (!canSave) return;
    setSaving(true);
    setError(undefined);
    try {
      const created = await onCreateTeam({
        title: name.trim(),
        lead_agent_id: manager.id,
        member_agent_ids: [manager.id, ...members],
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
      </div>
      {children}
      {chooseRepo ? (
        <ScionRepositoryPicker
          value={selectedRepo}
          initiallyOpen
          onCancel={() => setChooseRepo(false)}
          onBack={() => setChooseRepo(false)}
          onChange={(repo) => {
            if (repo !== selectedRepo) setDraft((current) => current.filter((id) => !id.startsWith("scion_remote:")));
            setSelectedRepo(repo);
            setChooseRepo(false);
          }}
          disabled={saving}
          t={t}
        />
      ) : (
        <Button size="sm" variant="secondaryGray" disabled={saving} onClick={() => setChooseRepo(true)}>
          {selectedRepo ? "Scion · " + selectedRepo : t("scionChoose")}
        </Button>
      )}
      <div className={styles.list}>
        <ul className={styles.items}>
          <li className={classNames(styles.row, styles.squadHostRow)}>
            <Check className={styles.rowCheck} size={15} aria-hidden="true" />
            <span className={classNames("iaAvatarFrame", styles.rowIcon)} aria-hidden="true">
              <AgentAvatarContent avatar={manager.avatar} fallback={manager.name.slice(0, 1)} />
            </span>
            <span className={styles.rowName} title={manager.name}>
              {manager.name}
            </span>
            <span className={styles.rowBadge}>{t(selectedRepo ? "scionLeader" : "iaSquadHost")}</span>
          </li>
          {candidates.map(({ id, name, avatar }) => (
            <li key={id}>
              <label className={classNames(styles.row, styles.squadRow)} title={name}>
                <Checkbox
                  checked={draft.includes(id)}
                  disabled={saving}
                  aria-label={name}
                  onCheckedChange={(checked) => {
                    setError(undefined);
                    setDraft((current) => (checked ? [...current, id] : current.filter((value) => value !== id)));
                  }}
                />
                <span className={classNames("iaAvatarFrame", styles.rowIcon)} aria-hidden="true">
                  <AgentAvatarContent avatar={avatar} fallback={name.slice(0, 1)} />
                </span>
                <span className={styles.rowName}>{name}</span>
              </label>
            </li>
          ))}
          {selectedRepo && candidatesRemote.length > 0 && <li className={styles.remoteHeading}>{t("scionRemote")}</li>}
          {selectedRepo &&
            candidatesRemote.map((agent) => {
              const id = "scion_remote:" + agent.agent_id;
              return (
                <li key={id}>
                  <label className={classNames(styles.row, styles.squadRow)} title={agent.canonical_name}>
                    <Checkbox
                      checked={draft.includes(id)}
                      disabled={saving}
                      aria-label={
                        agent.local_id && candidates.some((item) => item.id === agent.local_id)
                          ? scionAgentName(agent) + " · Scion"
                          : scionAgentName(agent)
                      }
                      onCheckedChange={(checked) =>
                        setDraft((current) => (checked ? [...current, id] : current.filter((item) => item !== id)))
                      }
                    />
                    <span className={styles.rowName}>
                      {scionAgentName(agent)} · {agent.created_by} · Scion
                    </span>
                    <span className={styles.rowBadge}>{t(scionAgentStatus(agent))}</span>
                  </label>
                </li>
              );
            })}
        </ul>
        {!selectedRepo ? (
          <p className={styles.empty}>{t("scionChooseFirst")}</p>
        ) : remote.isError ? (
          <InlineError>{t("scionRegistryFailed")}</InlineError>
        ) : remote.isPending ? (
          <p role="status">{t("loading")}</p>
        ) : !candidatesRemote.length ? (
          <p className={styles.empty}>{t("scionRegistryEmpty")}</p>
        ) : null}
        {!candidates.length && !candidatesRemote.length ? (
          <p className={styles.empty}>{t(agents.length > 1 ? "iaTargetEmpty" : "teamNoMembersHint")}</p>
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
          {!members.length ? <InlineError role="alert">{t("iaSquadEmpty")}</InlineError> : null}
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
            {members.length ? t("iaSquadSelected", { count: members.length }) : t("iaSquadEmpty")}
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
          </div>
          <div className={styles.squadActions}>
            <Button
              variant="secondaryGray"
              size="sm"
              disabled={!members.length || teamActionBusy || remoteIDs.length > 0}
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
              disabled={
                !members.length ||
                remoteIDs.some((id) => !remote.data?.agents.some((agent) => "scion_remote:" + agent.agent_id === id))
              }
              onClick={() => onChange({ kind: "squad", members }, undefined, selectedRepo)}
            >
              {t("iaSquadStart")}
            </Button>
          </div>
        </div>
      )}
    </>
  );
}
