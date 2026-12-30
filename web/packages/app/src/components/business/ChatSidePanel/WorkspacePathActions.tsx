import styles from "./WorkspacePathActions.module.css";
import { useState, type ReactElement, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, Ellipsis, FolderOpen } from "lucide-react";
import {
  Button,
  DropdownMenuRoot,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubTrigger,
  DropdownMenuSubContent,
} from "@/components/ui";
import {
  attachmentCapability,
  fetchFileLocation,
  fileContentURL,
  openFileLocation,
  type WorkspaceLocation,
} from "@/api/chatFiles";
import { apiErrorCode } from "@/api/client";
import { writeTextToClipboard } from "@/shared/lib/clipboard";
import type { ComposerFileReference } from "@/models/fileReferences";
import type { MessageAttachment } from "@/models/attachments";
import type { TranslateFn } from "@/models/conversations";
import { copyableFileText } from "@/components/business/DocumentPreviewPanel";

type MenuAnchor = { left: number; top: number; close: () => void };

type FileMenuProps = {
  roomID: string;
  reference: ComposerFileReference;
  token?: string;
  workspaceDir?: string;
  accountKey?: string;
  location?: WorkspaceLocation;
  active?: boolean;
  t: TranslateFn;
};

export function WorkspacePathActions({
  children,
  anchor,
  ...props
}: FileMenuProps & { children?: ReactNode; anchor?: MenuAnchor }) {
  const [opened, setOpened] = useState(Boolean(anchor));
  const { reference, t } = props;
  const label = children ? t("chatFileActions", { name: reference.name }) : t("chatOpenPath");
  function show(value: boolean) {
    setOpened(value);
    if (!value) anchor?.close();
  }
  return (
    <div
      className={children ? styles.row : styles.actions}
      onContextMenu={
        children
          ? (event) => {
              event.preventDefault();
              show(true);
            }
          : undefined
      }
    >
      {children}
      <DropdownMenuRoot open={opened} onOpenChange={show}>
        <DropdownMenuTrigger asChild>
          {anchor ? (
            <button
              type="button"
              aria-label={label}
              tabIndex={-1}
              className={styles.anchor}
              style={{ left: anchor.left, top: anchor.top }}
            />
          ) : (
            <Button
              className={children ? styles.more : undefined}
              iconOnly
              size="sm"
              variant="tertiaryGray"
              aria-label={label}
              title={label}
            >
              {children ? (
                <Ellipsis size={16} />
              ) : (
                <span className={styles.icons}>
                  <FolderOpen size={16} />
                  <ChevronDown size={12} />
                </span>
              )}
            </Button>
          )}
        </DropdownMenuTrigger>
        <DropdownMenuContent className={styles.menu} size="sm" collisionPadding={8} align={anchor ? "start" : "end"}>
          <FileMenuItems {...props} onDone={() => show(false)} />
        </DropdownMenuContent>
      </DropdownMenuRoot>
    </div>
  );
}

export function AttachmentFileMenu({
  roomID,
  files,
  t,
  children,
}: {
  roomID: string;
  files: readonly MessageAttachment[];
  t: TranslateFn;
  children: ReactElement;
}) {
  const [opened, setOpened] = useState(false);
  function actions(file: MessageAttachment) {
    return (
      <FileMenuItems
        key={file.id}
        roomID={roomID}
        reference={{ source: "attachment", attachment_id: file.id, name: file.name, label: file.name }}
        token={attachmentCapability(file)}
        t={t}
        onDone={() => setOpened(false)}
      />
    );
  }
  return (
    <DropdownMenuRoot modal={false} open={opened} onOpenChange={setOpened}>
      <DropdownMenuTrigger asChild>{children}</DropdownMenuTrigger>
      <DropdownMenuContent className={styles.menu} size="sm" collisionPadding={8}>
        {files.length === 1
          ? actions(files[0])
          : files.map((file) => (
              <DropdownMenuSub key={file.id}>
                <DropdownMenuSubTrigger>
                  <span className="truncate" title={file.name}>
                    {file.name}
                  </span>
                  <ChevronRight aria-hidden size={16} className="ml-auto shrink-0" />
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className={styles.menu} collisionPadding={8}>
                  {actions(file)}
                </DropdownMenuSubContent>
              </DropdownMenuSub>
            ))}
      </DropdownMenuContent>
    </DropdownMenuRoot>
  );
}

// Mount inside the open menu so scrolling a transcript never resolves file locations.
function FileMenuItems({
  roomID,
  reference,
  token = "",
  workspaceDir = "",
  accountKey,
  location,
  active = true,
  t,
  onDone,
}: FileMenuProps & { onDone: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const query = useQuery({
    queryKey: ["chat-file-location", roomID, reference, token, workspaceDir, accountKey],
    queryFn: ({ signal }) => fetchFileLocation(roomID, reference, token, signal, workspaceDir),
    enabled: active && !location,
    retry: false,
  });
  const current = location ?? (query.isError ? undefined : query.data);
  const targets = current?.open_targets ?? [];
  const system = targets.find((item) => item.id === "system");
  const terminal = targets.find((item) => item.id === "terminal");
  const apps = targets.filter((item) => item !== system && item !== terminal);
  const preferred = apps.find((app) => app.default);
  const code = apps.find((app) => app.id === "vscode" || /^(visual studio code|vs code)$/i.test(app.label ?? ""));
  const downloadOnly = reference.source === "attachment" && apiErrorCode(query.error) === "workspace_open_denied";
  const file = downloadOnly || Boolean(current && !current.directory);
  const absolutePath = current?.absolute_path ?? "";
  const contentURL = () => fileContentURL(roomID, reference, token, workspaceDir);

  function run(action: () => Promise<void>, failure: string) {
    return async (event: Event) => {
      event.preventDefault();
      if (busy) return;
      setBusy(true);
      setError("");
      try {
        await action();
        onDone();
      } catch {
        setError(t(failure));
      } finally {
        setBusy(false);
      }
    };
  }
  function open(id: string) {
    return run(() => openFileLocation(roomID, reference, id, token, workspaceDir), "chatOpenFailed");
  }
  async function copy(value: string) {
    if (!(await writeTextToClipboard(value))) throw new Error("Clipboard unavailable");
  }
  function save() {
    const link = document.createElement("a");
    link.href = contentURL();
    link.download = reference.name;
    link.click();
  }
  const appItems = apps.map((app) => (
    <DropdownMenuItem key={app.id} disabled={busy} onSelect={open(app.id)}>
      {app.label ?? app.id}
      {app.default ? ` (${t("chatOpenDefault")})` : ""}
    </DropdownMenuItem>
  ));
  return (
    <>
      {query.isFetching && !location ? (
        <DropdownMenuItem disabled>{t("chatWorkspaceLocationLoading")}</DropdownMenuItem>
      ) : query.isError && !location && !downloadOnly ? (
        <DropdownMenuItem disabled>
          {t(
            apiErrorCode(query.error) === "workspace_file_unavailable"
              ? "chatWorkspacePathGone"
              : "chatWorkspaceLocationFailed",
          )}
        </DropdownMenuItem>
      ) : null}
      {file && preferred ? (
        <DropdownMenuItem disabled={busy} onSelect={open(preferred.id)}>
          {t("chatOpenFile")}
        </DropdownMenuItem>
      ) : null}
      {file && code ? (
        <DropdownMenuItem disabled={busy} onSelect={open(code.id)}>
          {t("chatOpenVSCode")}
        </DropdownMenuItem>
      ) : null}
      {apps.length > 1 ? (
        <DropdownMenuSub>
          <DropdownMenuSubTrigger disabled={busy}>
            {t("chatOpenWith")}
            <ChevronRight aria-hidden size={16} className="ml-auto" />
          </DropdownMenuSubTrigger>
          <DropdownMenuSubContent className={styles.menu} collisionPadding={8}>
            {appItems}
          </DropdownMenuSubContent>
        </DropdownMenuSub>
      ) : code ? null : (
        appItems
      )}
      {apps.length ? <DropdownMenuSeparator /> : null}
      {file ? (
        <DropdownMenuItem disabled={busy} onSelect={save}>
          {t("chatSaveAs")}
        </DropdownMenuItem>
      ) : null}
      {!downloadOnly ? (
        <DropdownMenuItem
          disabled={busy || !absolutePath}
          onSelect={run(() => copy(absolutePath), "chatCopyPathFailed")}
        >
          {t("chatCopyPath")}
        </DropdownMenuItem>
      ) : null}
      {file ? (
        <DropdownMenuItem
          disabled={busy}
          onSelect={run(
            async () => copy(await copyableFileText(reference.name, contentURL())),
            "chatCopyContentsFailed",
          )}
        >
          {t("chatCopyContents")}
        </DropdownMenuItem>
      ) : null}
      {system ? (
        <DropdownMenuItem disabled={busy} onSelect={open(system.id)}>
          {t(file && navigator.platform.startsWith("Mac") ? "chatRevealFinder" : "chatOpenSystem")}
        </DropdownMenuItem>
      ) : null}
      {terminal ? (
        <DropdownMenuItem disabled={busy} onSelect={open(terminal.id)}>
          {t("chatOpenTerminal")}
        </DropdownMenuItem>
      ) : null}
      {error ? (
        <div className={styles.error} role="alert">
          {error}
        </div>
      ) : null}
    </>
  );
}
