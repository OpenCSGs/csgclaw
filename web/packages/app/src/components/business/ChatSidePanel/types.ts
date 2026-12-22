import type { ComposerFileReference } from "@/models/fileReferences";
import type { IMMessage } from "@/models/conversations";

import type { WorkspaceAccess } from "@/hooks/workspace/useWorkspaceDirectory";

export type ChatFileAgent = { id: string; name: string };
export type ChatFileScope = {
  roomID: string;
  scionRepository?: string;
  workspaceDir?: string;
  workspaceAccess?: WorkspaceAccess;
  automaticWorkspace?: boolean;
  direct?: boolean;
  directFiles?: boolean;
  sharedWorkspace?: boolean;
  userID: string;
  agents: ChatFileAgent[];
  defaultAgentID: string;
  retainedMessages?: IMMessage[];
  messages?: IMMessage[];
};
export type ReferenceFile = (reference: ComposerFileReference) => void;
