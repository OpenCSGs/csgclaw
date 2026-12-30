import { useContext, useEffect, useMemo, useState } from "react";
import { ScionContext } from "@/components/business/ScionContext";
import { ScionFileIcon } from "./ScionFileIcon";
import { useQuery } from "@tanstack/react-query";
import { ScionHeader } from "./ScionHeader";
import { DocumentPreviewPanel } from "@/components/business/DocumentPreviewPanel";
import { Check, ArrowLeft, Folder, GitBranch, ChevronRight } from "lucide-react";
import { QuoteIcon } from "@/components/business/Icons";
import { Button, Combobox, SegmentedControl, IconButton, Tooltip } from "@/components/ui";
import { readScionBinary, scionBrowse, scionRefs } from "@/api/scionRooms";
import type { TranslateFn } from "@/models/conversations";
import { scionURL } from "@/models/scion";
import { renderScionMarkdown } from "./scionMarkdown";
import styles from "./ScionFiles.module.css";

const isDirectory = (kind: string) => ["dir", "directory", "tree"].includes(kind);
function fileSize(size: number) {
  if (!Number.isFinite(size)) return "";
  if (size < 1024) return size + " B";
  if (size < 1048576) return (size / 1024).toFixed(1) + " KB";
  return (size / 1048576).toFixed(1) + " MB";
}
type Props = { room: string; repo: string; t: TranslateFn; onReference?: (path: string, url: string) => void };
type Location = { revision?: string; path: string; file: boolean; mode?: "preview" | "source" };
export function ScionFiles({ room, repo, t, onReference }: Props) {
  const actions = useContext(ScionContext);
  const [branch, setBranch] = useState("");
  const [location, setLocation] = useState<Location>({ path: "", file: false });
  const link = actions?.fileLink;
  useEffect(() => {
    if (link) setLocation({ path: link.path, file: !!link.path, revision: link.revision });
  }, [link]);
  const refs = useQuery({
    queryKey: ["scion-refs", room],
    queryFn: ({ signal }) => scionRefs(room, signal),
    retry: false,
    refetchOnWindowFocus: false,
  });
  const branches = refs.data?.branches ?? [];
  const active = branch || refs.data?.default_branch || "";
  const revision = location.revision || branches.find((b) => b.name === active)?.changeset || "";
  const { path, file, mode = "preview" } = location;
  const op = file ? "read" : "list";
  const data = useQuery({
    queryKey: ["scion-browse", room, revision, path, op],
    queryFn: ({ signal }) => scionBrowse(room, revision, path, op, signal),
    enabled: !!revision,
    retry: false,
    staleTime: Infinity,
    gcTime: 0,
  });
  const url = scionURL(repo);
  const source =
    url +
    (file ? "/blob/" : "/tree/") +
    revision +
    (path ? "/" + path.split("/").map(encodeURIComponent).join("/") : "");
  const text = file && !data.data?.binary ? data.data?.content : null;
  const markdown = !!text && /\.(md|markdown)$/i.test(path);
  const html = useMemo(() => (markdown ? renderScionMarkdown(text, source) : ""), [markdown, text, source]);
  const entries = [...(data.data?.entries ?? [])].sort(
    (a, b) =>
      Number(isDirectory(b.kind)) - Number(isDirectory(a.kind)) ||
      a.name.localeCompare(b.name, undefined, { numeric: true }),
  );
  const local = file && data.data?.binary ? actions?.binary?.(path, revision) : undefined;
  const preview = useQuery({
    queryKey: ["scion-binary", room, revision, path],
    queryFn: ({ signal }) => readScionBinary(room, revision, path, signal),
    enabled: !!(actions && !actions.binary && file && data.data?.binary),
    retry: false,
    gcTime: 0,
    staleTime: Infinity,
  });
  const binary = local ?? preview.data;
  const target = { path, revision, branch: location.revision ? "" : active };
  const picked = actions?.selected(target);
  const cite =
    actions && file && data.data ? (
      <Button
        size="sm"
        variant="secondaryGray"
        disabled={picked || actions.disabled}
        onClick={() => actions.cite(target)}
      >
        {picked ? <Check size={15} /> : <QuoteIcon size={15} />}
        {t(picked ? "scionInDraft" : "scionCite")}
      </Button>
    ) : null;
  const parts = path ? path.split("/") : [];
  const goUp = () => setLocation({ path: parts.slice(0, -1).join("/"), file: false });
  const backControl = (
    <Button
      iconOnly
      size="sm"
      variant="tertiaryGray"
      aria-label={t("scionUp")}
      title={t("scionUp")}
      data-room-back={actions ? true : undefined}
      onClick={goUp}
    >
      <ArrowLeft size={15} />
    </Button>
  );
  return (
    <section data-room-files={!!actions} className={styles.panel} aria-label={t("scionRepo")}>
      <ScionHeader
        repo={repo}
        href={revision ? source : url}
        t={t}
        busy={refs.isFetching || data.isFetching}
        onRefresh={() => {
          void refs.refetch();
          if (revision) void data.refetch();
          if (preview.isError) void preview.refetch();
        }}
      />
      <div className={styles.bar}>
        <Combobox
          size="sm"
          value={active}
          disabled={!branches.length}
          triggerProps={{ "aria-label": t("scionBranch") }}
          selectedLabel={
            <span className={styles.branch}>
              <GitBranch size={15} />
              <span>{location.revision?.slice(0, 8) || active || t("scionBranch")}</span>
            </span>
          }
          searchPlaceholder={t("scionBranch")}
          options={branches.map((b) => ({ value: b.name, label: b.name }))}
          onValueChange={(name) => {
            setBranch(name);
            setLocation({ path: "", file: false });
          }}
        />
        {actions && file && cite}
        {revision && !(actions && file) && (
          <span className={styles.revision} title={revision}>
            {revision.slice(0, 8)}
          </span>
        )}
      </div>
      {!binary && (
        <div className={styles.crumbs}>
          {path ? backControl : <Folder size={15} />}
          <div className={styles.path} title={path || repo}>
            {parts.length > 1 && (
              <button type="button" onClick={() => setLocation({ path: "", file: false })}>
                {t("scionRoot")}
              </button>
            )}
            {parts.length > 2 && <span>…</span>}
            {parts.length > 1 && (
              <>
                <ChevronRight size={12} />
                <button type="button" onClick={() => setLocation({ path: parts.slice(0, -1).join("/"), file: false })}>
                  {parts.at(-2)}
                </button>
                <ChevronRight size={12} />
              </>
            )}
            <strong>{parts.at(-1) || t("scionRoot")}</strong>
          </div>
          {!file && data.data && <small>{t("scionDirectory", { count: entries.length })}</small>}
          {markdown && (
            <SegmentedControl
              size="sm"
              className={styles.mode}
              label={t("attachmentPreviewViewMode")}
              value={mode}
              onChange={(mode) => setLocation({ ...location, mode })}
              options={[
                { value: "preview", label: t("workspacePreviewPreviewTab") },
                { value: "source", label: t("workspacePreviewCodeTab") },
              ]}
            />
          )}
        </div>
      )}
      {refs.isError || data.isError || preview.isError ? (
        <p role="alert">
          {t("scionFailed")}{" "}
          <Button
            variant="linkColor"
            size="sm"
            onClick={() => void (refs.isError ? refs.refetch() : preview.isError ? preview.refetch() : data.refetch())}
          >
            {t("retry")}
          </Button>
        </p>
      ) : refs.isLoading || data.isLoading || preview.isLoading ? (
        <p role="status">{t("scionWorking")}</p>
      ) : !revision ? (
        <p>{t("scionNoBranch")}</p>
      ) : binary ? (
        <div className={styles.viewer}>
          <DocumentPreviewPanel
            key={revision + path}
            mode="embedded"
            items={[{ file: binary, id: path, name: binary.name, mediaType: binary.type, sizeBytes: binary.size }]}
            index={0}
            onIndexChange={() => {}}
            t={t}
            embeddedBackControl={backControl}
            onClose={goUp}
          />
        </div>
      ) : file ? (
        <div className={styles.content} key={mode}>
          {data.data?.truncated && <p role="status">{t("scionTruncated")}</p>}
          {text == null ? (
            <p>{t("scionBinary")}</p>
          ) : !text ? (
            <p>{t("resourcesWorkspaceEmptyFile")}</p>
          ) : markdown && mode === "preview" ? (
            <article className={styles.markdown} aria-label={path} dangerouslySetInnerHTML={{ __html: html }} />
          ) : (
            <pre>{text}</pre>
          )}
        </div>
      ) : (
        <div className={styles.content}>
          {!entries.length && <p>{t("scionEmptyDir")}</p>}
          {entries.map((entry) => {
            const dir = isDirectory(entry.kind);
            const filePath = [path, entry.name].filter(Boolean).join("/");
            const item = { path: filePath, revision, branch: location.revision ? "" : active };
            const selected = actions?.selected(item);
            const row = (
              <button
                key={entry.name}
                data-directory={dir}
                title={entry.name}
                aria-label={entry.name}
                className={styles.entry}
                type="button"
                onClick={() => setLocation({ path: filePath, file: !dir })}
              >
                <ScionFileIcon name={entry.name} isFolder={dir} />
                <span className={styles.entryName}>{entry.name}</span>
                {dir ? <ChevronRight size={14} /> : <small>{fileSize(entry.size)}</small>}
              </button>
            );
            if (!actions)
              return (
                <div className={styles.entryRow} key={entry.name}>
                  {row}
                  {onReference && (
                    <IconButton
                      size="sm"
                      variant="tertiaryGray"
                      icon={<QuoteIcon />}
                      iconSize={16}
                      label={t("scionReferenceFile", { name: entry.name })}
                      onClick={() =>
                        onReference(
                          filePath,
                          url +
                            (dir ? "/tree/" : "/blob/") +
                            revision +
                            "/" +
                            filePath.split("/").map(encodeURIComponent).join("/"),
                        )
                      }
                    />
                  )}
                </div>
              );
            if (dir)
              return (
                <div key={entry.name} className={styles.fileRow}>
                  {row}
                </div>
              );
            return (
              <div key={entry.name} className={styles.fileRow} data-picked={selected}>
                {row}
                <Tooltip
                  disableHoverableContent
                  contentProps={{ side: "top", align: "end", sideOffset: 6 }}
                  content={t(selected ? "scionInDraft" : "scionCite")}
                >
                  <IconButton
                    variant="tertiaryGray"
                    size="sm"
                    iconSize={16}
                    icon={selected ? <Check /> : <QuoteIcon />}
                    label={t(selected ? "scionInDraft" : "scionCite") + " " + entry.name}
                    disabled={actions.disabled}
                    aria-disabled={selected || actions.disabled}
                    onClick={() => {
                      if (!selected) actions.cite(item);
                    }}
                  />
                </Tooltip>
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
