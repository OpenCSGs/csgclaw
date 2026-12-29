import { startTransition, useEffect, useRef, useState } from "react";
import { agentMatchesUser, userDisplayName } from "@/models/conversations";
import { scionAgentIDForUser } from "@/models/scion";
import { WorkspacePaneTypes } from "@/models/routing";
import type { IMUser } from "@/models/conversations";
import type { ProfilePreviewAnchorRect, ProfilePreviewController, UseProfilePreviewControllerArgs } from "./types";

type ProfilePreviewState = {
  anchorEl: HTMLElement;
  anchorRect: ProfilePreviewAnchorRect;
  id: string;
  type: "user" | typeof WorkspacePaneTypes.agent | "scion";
  repository?: string;
};

export function useProfilePreviewController({
  agentItems,
  scionRepository,
  cloudAgentOnline,
  cloudAgentUserID,
  closeConversationTools,
  openAgentDirectMessage,
  selectAgent,
  t,
  usersById,
}: UseProfilePreviewControllerArgs): ProfilePreviewController {
  const [profilePreview, setProfilePreview] = useState<ProfilePreviewState | null>(null);
  const profilePreviewRef = useRef<HTMLElement | null>(null);

  useEffect(() => {
    const activePreview = profilePreview;
    if (!activePreview || activePreview.type === "scion") {
      return undefined;
    }
    const activeAnchor = activePreview.anchorEl;

    function handlePointerDown(event: MouseEvent) {
      const preview = profilePreviewRef.current;
      if (
        !preview ||
        !(event.target instanceof Node) ||
        preview.contains(event.target) ||
        activeAnchor.contains(event.target)
      ) {
        return;
      }
      setProfilePreview(null);
    }

    function handleViewportChange() {
      setProfilePreview(null);
    }

    function handleKeyDown(event: KeyboardEvent) {
      if (event.key !== "Escape") {
        return;
      }
      setProfilePreview(null);
      activeAnchor.focus();
    }

    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    window.addEventListener("resize", handleViewportChange);
    window.addEventListener("scroll", handleViewportChange, true);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
      window.removeEventListener("resize", handleViewportChange);
      window.removeEventListener("scroll", handleViewportChange, true);
    };
  }, [profilePreview]);

  const previewUser =
    profilePreview && profilePreview.type !== "scion" ? (usersById.get(profilePreview.id) ?? null) : null;
  const previewAgent =
    profilePreview && profilePreview.type !== "scion"
      ? (agentItems.find((item) => item.id === profilePreview.id || agentMatchesUser(item, previewUser)) ?? null)
      : null;

  function profileTargetForUser(user: IMUser | null | undefined) {
    if (!user?.id) {
      return null;
    }
    const agentID = scionAgentIDForUser(user);
    if (agentID) return { type: "scion" as const, id: agentID, repository: scionRepository };
    const agent = agentItems.find((item) => agentMatchesUser(item, user));
    const id = String(agent?.id || user.id).trim();
    if (!id) {
      return null;
    }
    return {
      id,
      type: agent ? WorkspacePaneTypes.agent : ("user" as const),
    };
  }

  function openProfilePreview(user: IMUser | null | undefined, anchor: HTMLElement | null | undefined) {
    const target = profileTargetForUser(user);
    if (!target || !anchor) {
      return;
    }
    const rect = anchor.getBoundingClientRect();
    setProfilePreview((current) => {
      if (current?.type === target.type && current?.id === target.id) {
        return null;
      }
      return {
        ...target,
        anchorRect: {
          top: rect.top,
          right: rect.right,
          bottom: rect.bottom,
          left: rect.left,
        },
        anchorEl: anchor,
      };
    });
    closeConversationTools();
  }

  function openParticipantPreview(user: IMUser | null | undefined, anchor: HTMLElement | null | undefined) {
    openProfilePreview(user, anchor);
  }

  function closeProfilePreview() {
    setProfilePreview(null);
  }

  return {
    closeProfilePreview,
    openParticipantPreview,
    scionProfileProps:
      profilePreview?.type === "scion"
        ? {
            agentID: profilePreview.id,
            repository: profilePreview.repository,
            trigger: profilePreview.anchorEl,
            onClose: closeProfilePreview,
            t,
          }
        : null,
    profilePreviewProps:
      profilePreview && profilePreview.type !== "scion" && (previewAgent || previewUser)
        ? {
            previewRef: profilePreviewRef,
            agent: previewAgent,
            user:
              previewUser?.role === "cloud"
                ? {
                    ...previewUser,
                    name: userDisplayName(previewUser.id, usersById),
                    is_online: previewUser.id === cloudAgentUserID ? cloudAgentOnline : null,
                  }
                : previewUser,
            anchorRect: profilePreview.anchorRect,
            t,
            onClose: closeProfilePreview,
            onOpenAgent: (item) => {
              closeProfilePreview();
              startTransition(() => {
                selectAgent(item);
              });
            },
            onOpenDM: async (item) => {
              closeProfilePreview();
              await openAgentDirectMessage(item);
            },
          }
        : null,
  };
}
