import { PanelEmptyState } from "@/components/business/PanelEmptyState";
import { EntityField, EntityAvatar, EntityHeader, EntityPane } from "@/components/business/EntityDetail";
import humanDetailPaneStyles from "./HumanDetailPane.module.css";
import { StatusBadge, TextArea } from "@/components/ui";
import { Check, CheckCircle2, Edit3, Link2 } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { AgentAvatarPicker } from "@/components/business/AgentAvatar";
import { avatarFallbackText } from "@/shared/avatar";
import { localizeRole } from "@/shared/i18n";
import { feishuHumanParticipant } from "@/models/conversations";
import type { IMUser, LocaleCode, TranslateFn } from "@/models/conversations";

type VoidOrPromise = void | Promise<void>;

export type HumanDetailPaneProps = {
  avatarBusy?: boolean;
  avatarError?: string;
  descriptionBusy?: boolean;
  descriptionError?: string;
  locale?: LocaleCode;
  onAvatarChange?: (avatar: string) => VoidOrPromise;
  onDescriptionSave?: (description: string) => VoidOrPromise;
  t?: TranslateFn;
  user?: IMUser | null;
};

export function HumanDetailPane({
  avatarBusy = false,
  avatarError = "",
  descriptionBusy = false,
  descriptionError = "",
  onAvatarChange = () => {},
  onDescriptionSave = () => {},
  t = (key) => key,
  user = null,
}: HumanDetailPaneProps) {
  const [descriptionDraft, setDescriptionDraft] = useState("");
  const [isEditingDescription, setIsEditingDescription] = useState(false);
  const descriptionInputRef = useRef<HTMLTextAreaElement | null>(null);
  const descriptionTriggerRef = useRef<HTMLButtonElement>(null);
  const skipDescriptionAutosaveRef = useRef(false);

  useEffect(() => {
    setDescriptionDraft(String(user?.description || ""));
  }, [user?.description, user?.id]);

  useEffect(() => {
    if (!isEditingDescription) {
      return;
    }
    descriptionInputRef.current?.focus();
  }, [isEditingDescription]);

  if (!user) {
    return (
      <EntityPane className={`${humanDetailPaneStyles["human-detail-pane"]}`}>
        <PanelEmptyState title={t("humanDetailMissing")} description={t("humanDetailMissingHint")} />
      </EntityPane>
    );
  }

  const displayName = user.id === "user-admin" ? t("iaMembersPanelYou") : user.name || user.id;
  const role = localizeRole(user.role || "admin", t);
  const online = user.is_online !== false;
  const currentDescription = String(user.description || "");
  const defaultAdminDescription =
    "Human operator. Agents can @admin to ask clarifying questions, request confirmation, and double-check important decisions before continuing.";
  const localizedDefaultAdminDescription = t("humanDefaultAdminDescription");
  const displayDescription =
    user.id === "user-admin" && currentDescription === defaultAdminDescription
      ? localizedDefaultAdminDescription
      : currentDescription;
  const descriptionChanged = descriptionDraft.trim() !== currentDescription.trim();
  const saveDescriptionIfChanged = (description: string) => {
    if (skipDescriptionAutosaveRef.current) {
      skipDescriptionAutosaveRef.current = false;
      return;
    }
    if (!descriptionBusy && description.trim() !== currentDescription.trim()) {
      void onDescriptionSave(description);
    }
  };
  const cancelDescriptionEdit = () => {
    skipDescriptionAutosaveRef.current = true;
    setDescriptionDraft(currentDescription);
    setIsEditingDescription(false);
    requestAnimationFrame(() => descriptionTriggerRef.current?.focus());
  };

  return (
    <EntityPane className={`${humanDetailPaneStyles["human-detail-pane"]}`}>
      <header className={humanDetailPaneStyles["human-overview-card"]}>
        <EntityHeader
          as="div"
          avatar={
            <EntityAvatar
              className={`${humanDetailPaneStyles["human-detail-avatar"]} agent-header-avatar-picker`}
              aria-busy={avatarBusy}
            >
              <AgentAvatarPicker
                disabled={avatarBusy}
                fallback={avatarFallbackText(user.avatar, displayName, user.id)}
                value={user.avatar}
                t={t}
                mode="edit"
                onChange={(avatar) => void onAvatarChange(avatar)}
              />
            </EntityAvatar>
          }
          title={
            <>
              <h1>{displayName}</h1>
              <StatusBadge tone={online ? "positive" : "neutral"} className={`${online ? "online" : ""}`}>
                {online ? t("humanStatusOnline") : t("humanStatusOffline")}
              </StatusBadge>
            </>
          }
          actions={
            <div className={`entity-toolbar ${humanDetailPaneStyles["human-detail-toolbar"]}`}>
              {descriptionBusy ? (
                <span className={humanDetailPaneStyles["human-save-status"]} role="status">
                  {t("agentSavingChanges")}
                </span>
              ) : !descriptionChanged ? (
                <span className={humanDetailPaneStyles["human-save-status"]} role="status">
                  <Check aria-hidden="true" size={16} strokeWidth={2.5} />
                  {t("agentSaved")}
                </span>
              ) : null}
            </div>
          }
          className={`${humanDetailPaneStyles["human-detail-header"]}`}
        >
          {isEditingDescription ? (
            <div className={humanDetailPaneStyles["human-description-editor"]}>
              <label className={humanDetailPaneStyles["human-description-field"]}>
                <span className="sr-only">{t("humanDescriptionLabel")}</span>
                <TextArea
                  ref={descriptionInputRef}
                  value={descriptionDraft}
                  rows={4}
                  disabled={descriptionBusy}
                  onBlur={(event) => {
                    setIsEditingDescription(false);
                    saveDescriptionIfChanged(event.currentTarget.value);
                  }}
                  onChange={(event) => setDescriptionDraft(event.currentTarget.value)}
                  onKeyDown={(event) => {
                    if (event.key === "Escape" && !event.nativeEvent.isComposing) {
                      event.stopPropagation();
                      event.preventDefault();
                      cancelDescriptionEdit();
                      event.currentTarget.blur();
                    }
                  }}
                  placeholder={t("humanDescriptionLabel")}
                />
              </label>
            </div>
          ) : (
            <button
              type="button"
              ref={descriptionTriggerRef}
              title={displayDescription}
              className={`entity-description-display ${descriptionDraft ? "" : "is-empty"}`.trim()}
              aria-label={t("humanDescriptionLabel")}
              onClick={() => setIsEditingDescription(true)}
            >
              <span className="entity-description-display-copy">
                {displayDescription || t("humanDescriptionLabel")}
              </span>
              <span className="entity-description-display-icon" aria-hidden="true">
                <Edit3 size={16} strokeWidth={1.8} />
              </span>
            </button>
          )}
          {avatarBusy || avatarError ? (
            <div className={humanDetailPaneStyles["human-avatar-feedback"]}>
              {avatarBusy ? (
                <span className={humanDetailPaneStyles["human-avatar-status"]} role="status">
                  {t("humanAvatarSaving")}
                </span>
              ) : null}
              {avatarError ? (
                <span className={humanDetailPaneStyles["human-avatar-error"]} role="alert">
                  {avatarError}
                </span>
              ) : null}
            </div>
          ) : null}
          {descriptionError ? (
            <div className={humanDetailPaneStyles["human-avatar-feedback"]}>
              <span className={humanDetailPaneStyles["human-avatar-error"]} role="alert">
                {descriptionError}
              </span>
            </div>
          ) : null}
        </EntityHeader>
      </header>

      <section className={humanDetailPaneStyles["human-info-panel"]}>
        <HumanChannelsSection t={t} user={user} />
        <section className={`${humanDetailPaneStyles["human-info-section"]} human-identity-section`}>
          <div
            className={`section-header-inline ${humanDetailPaneStyles["section-header-inline"]} ${humanDetailPaneStyles["human-info-section-header"]}`}
          >
            <div className={`section-label ${humanDetailPaneStyles["section-label"]}`}>{t("humanIdentitySection")}</div>
          </div>
          <div className={humanDetailPaneStyles["human-identity-fields"]}>
            <HumanField label={t("roleLabel")} value={role} />
            <HumanField label={t("userIDLabel")} value={user.user_id || user.id} />
          </div>
        </section>
      </section>
    </EntityPane>
  );
}

function HumanChannelsSection({ t, user }: { t: TranslateFn; user: IMUser }) {
  const feishuParticipant = feishuHumanParticipant(user);
  const connected = Boolean(feishuParticipant);
  const statusLabel = connected ? t("feishuConnected") : t("feishuDisconnected");
  const statusIcon = connected ? (
    <CheckCircle2 aria-hidden="true" size={16} strokeWidth={2.2} />
  ) : (
    <Link2 aria-hidden="true" size={16} strokeWidth={2.2} />
  );

  return (
    <section
      className={`${humanDetailPaneStyles["human-info-section"]} human-channels-section`}
      aria-labelledby="human-channels-title"
    >
      <div
        className={`section-header-inline ${humanDetailPaneStyles["section-header-inline"]} ${humanDetailPaneStyles["human-info-section-header"]}`}
      >
        <h2 id="human-channels-title" className={`section-label ${humanDetailPaneStyles["section-label"]}`}>
          {t("humanChannelsSection")}
        </h2>
      </div>
      <div className={humanDetailPaneStyles["human-channel-row"]}>
        <span className={humanDetailPaneStyles["human-channel-icon"]} aria-hidden="true">
          <img src="icons/feishu.png" alt="" />
        </span>
        <span className={humanDetailPaneStyles["human-channel-main"]}>
          <span className={humanDetailPaneStyles["human-channel-name"]}>{t("feishuChannelName")}</span>
          <span className={`${humanDetailPaneStyles["human-channel-status"]} ${connected ? "connected" : ""}`.trim()}>
            {statusIcon}
            {statusLabel}
          </span>
        </span>
      </div>
    </section>
  );
}

function HumanField({ label, value }: { label: string; value: string }) {
  return (
    <EntityField className={`${humanDetailPaneStyles["human-field"]}`} label={label}>
      <strong>{value}</strong>
    </EntityField>
  );
}
