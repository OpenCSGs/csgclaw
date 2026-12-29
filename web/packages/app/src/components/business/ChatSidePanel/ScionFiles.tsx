import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ScionHeader } from "./ScionHeader";
import { ArrowLeft, FileText, Folder, GitBranch, ChevronRight, FileCode2, FileImage, FileJson } from "lucide-react";
import { Button, Combobox, SegmentedControl } from "@/components/ui";
import { scionBrowse, scionRefs } from "@/api/scionRooms";
import type { TranslateFn } from "@/models/conversations";
import { scionURL } from "@/models/scion";
import { renderScionMarkdown } from "./scionMarkdown";
import styles from "./ScionFiles.module.css";

const isDirectory = (kind: string) => ["dir", "directory", "tree"].includes(kind);
function fileIcon(name: string) {
  if (/\.(png|jpe?g|gif|svg|webp)$/i.test(name)) return FileImage;
  if (/\.(json|yaml|yml|toml)$/i.test(name)) return FileJson;
  return /\.(go|rs|py|tsx?|jsx?|html|css|sh|sql|java)$/i.test(name) ? FileCode2 : FileText;
}
function fileSize(size: number) {
  if (!Number.isFinite(size)) return "";
  if (size < 1024) return size + " B";
  if (size < 1048576) return (size / 1024).toFixed(1) + " KB";
  return (size / 1048576).toFixed(1) + " MB";
}
type Props = { room: string; repo: string; t: TranslateFn; onReference?: (path: string, url: string) => void };
type Location = { path: string; file: boolean; mode?: "preview" | "source" };
export function ScionFiles({ room, repo, t, onReference }: Props) {
  const [branch, setBranch] = useState("");
  const [location, setLocation] = useState<Location>({ path: "", file: false });
  const refs = useQuery({
    queryKey: ["scion-refs", room],
    queryFn: ({ signal }) => scionRefs(room, signal),
    retry: false,
    refetchOnWindowFocus: false,
  });
  const branches = refs.data?.branches ?? [];
  const active = branch || refs.data?.default_branch || "";
  const revision = branches.find((b) => b.name === active)?.changeset || "";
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
  const parts = path ? path.split("/") : [];
  return (
    <section className={styles.panel} aria-label={t("scionRepo")}>
      <ScionHeader
        repo={repo}
        href={revision ? source : url}
        t={t}
        busy={refs.isFetching || data.isFetching}
        onRefresh={() => {
          void refs.refetch();
          if (revision) void data.refetch();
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
              <span>{active || t("scionBranch")}</span>
            </span>
          }
          searchPlaceholder={t("scionBranch")}
          options={branches.map((b) => ({ value: b.name, label: b.name }))}
          onValueChange={(name) => {
            setBranch(name);
            setLocation({ path: "", file: false });
          }}
        />
        {revision && (
          <span className={styles.revision} title={revision}>
            {revision.slice(0, 8)}
          </span>
        )}
      </div>
      <div className={styles.crumbs}>
        {path ? (
          <Button
            iconOnly
            size="sm"
            variant="tertiaryGray"
            aria-label={t("scionUp")}
            onClick={() => setLocation({ path: parts.slice(0, -1).join("/"), file: false })}
          >
            <ArrowLeft size={15} />
          </Button>
        ) : (
          <Folder size={15} />
        )}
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
      {refs.isError || data.isError ? (
        <p role="alert">{t("scionFailed")}</p>
      ) : refs.isLoading || data.isLoading ? (
        <p role="status">{t("scionWorking")}</p>
      ) : !revision ? (
        <p>{t("scionNoBranch")}</p>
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
            const Icon = dir ? Folder : fileIcon(entry.name);
            return (
              <div className={styles.entryRow} key={entry.name}>
                <button
                  data-directory={dir}
                  title={entry.name}
                  aria-label={entry.name}
                  className={styles.entry}
                  type="button"
                  onClick={() => setLocation({ path: [path, entry.name].filter(Boolean).join("/"), file: !dir })}
                >
                  <Icon size={16} />
                  <span>{entry.name}</span>
                  {dir ? <ChevronRight size={14} /> : <small>{fileSize(entry.size)}</small>}
                </button>
                {onReference && (
                  <button
                    type="button"
                    className={styles.reference}
                    aria-label={t("scionReferenceFile", { name: entry.name })}
                    onClick={() => {
                      const entryPath = [path, entry.name].filter(Boolean).join("/");
                      const entryURL = `${url}/${dir ? "tree" : "blob"}/${revision}/${entryPath.split("/").map(encodeURIComponent).join("/")}`;
                      onReference(entryPath, entryURL);
                    }}
                  >
                    @
                  </button>
                )}
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
