import { WorkspaceFeedback } from "@/components/business/Feedback";
import { OpenCSGConnectionDialog } from "@/components/business/OpenCSGConnectionDialog";
import { lazy, Suspense } from "react";
import { useWorkspaceDialogs } from "@/hooks/workspace/useWorkspaceDialogs";
import { useWorkspaceControllerContext } from "@/hooks/workspace";
import { workspaceShowsFloatingChat } from "@/models/routing";
import { loadRouteModule } from "@/routes/loadRouteModule";
import { AuthLoginNotice } from "../AuthLoginNotice";
import { FloatingChat } from "../FloatingChat";
import { ProfilePreviewPopover } from "../ProfilePreviewPopover";
import { OnboardingGuide } from "./OnboardingGuide";
import { AgentEditExitDialog } from "../WorkspaceModals/AgentEditExitDialog";
import { SkillUpdateDialog } from "@/components/business/SkillUpdateDialog";
import {
  AgentProfileModal,
  CreateModelProviderModal,
  CreateTeamModal,
  UpgradeModal,
  ConfigSettingsModal,
} from "../WorkspaceModals";

const SettingsPage = lazy(() =>
  loadRouteModule("settings", () =>
    import("@/pages/SettingsPage").then((module) => ({ default: module.SettingsPage })),
  ),
);
const HumanPage = lazy(() =>
  loadRouteModule("human-profile", () => import("@/pages/HumanPage").then((module) => ({ default: module.HumanPage }))),
);

export function WorkspaceOverlays() {
  const controller = useWorkspaceControllerContext();
  const { current } = useWorkspaceDialogs();
  const closeLabel = controller.sidebarProps?.t?.("close") || "Close";
  const showFloatingChat =
    workspaceShowsFloatingChat(controller.activePane) &&
    !(controller.ready && controller.taskEntry && controller.activePane.type === "conversation");

  return (
    <>
      <OnboardingGuide />
      <Suspense fallback={null}>
        {current === "settings" ? <SettingsPage /> : null}
        {current === "profile" ? <HumanPage /> : null}
      </Suspense>
      <WorkspaceFeedback />
      {controller.hubViewProps?.hub?.skillUpdateNames?.length ? (
        <SkillUpdateDialog
          key={controller.hubViewProps.hub.skillUpdateNames.join("\u0000")}
          names={controller.hubViewProps.hub.skillUpdateNames}
          mode={controller.hubViewProps.hub.skillUpdateMode}
          locale={controller.sidebarProps?.locale}
          t={controller.t}
          onClose={controller.hubViewProps.hub.finishSkillUpdates}
        />
      ) : null}
      <AuthLoginNotice
        notice={controller.authNotice}
        closeLabel={closeLabel}
        onDismiss={controller.onDismissAuthNotice}
      />
      {controller.openCSGLoginRequiredDialogProps ? (
        <OpenCSGConnectionDialog {...controller.openCSGLoginRequiredDialogProps} />
      ) : null}
      {showFloatingChat && controller.floatingChatProps ? <FloatingChat {...controller.floatingChatProps} /> : null}
      {controller.profilePreviewProps ? <ProfilePreviewPopover {...controller.profilePreviewProps} /> : null}
      {controller.createModelProviderModalProps ? (
        <CreateModelProviderModal {...controller.createModelProviderModalProps} />
      ) : null}
      {controller.createTeamModalProps ? <CreateTeamModal {...controller.createTeamModalProps} /> : null}
      {controller.upgradeModalProps ? <UpgradeModal {...controller.upgradeModalProps} /> : null}
      {controller.configModalProps ? <ConfigSettingsModal {...controller.configModalProps} /> : null}
      {controller.agentProfileModalProps ? <AgentProfileModal {...controller.agentProfileModalProps} /> : null}
      {controller.agentEditExitDialogProps ? <AgentEditExitDialog {...controller.agentEditExitDialogProps} /> : null}
    </>
  );
}
