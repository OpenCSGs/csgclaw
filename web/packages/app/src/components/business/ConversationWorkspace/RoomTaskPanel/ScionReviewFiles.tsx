import { useMemo, useRef, useState, useEffect } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ChevronRight,
  FileDiff,
  FileMinus,
  FilePlus,
  Folder,
  MessageCircle,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  X,
} from "lucide-react";
import { scionReviewDiff, type ScionReviewDetail, type ScionReviewFile } from "@/api/scionRooms";
import { Button, IconButton, SegmentedControl, TextInput } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { reviewFileEntries } from "@/models/scionReviewDiff";
import { buildVisibleWorkspaceEntries } from "@/models/workspace";
import { ScionReviewPatch } from "./ScionReviewPatch";
import styles from "./ScionReviewFiles.module.css";
import shared from "./ScionPlan.module.css";

export function ScionReviewFiles({
  room,
  review,
  onComment,
  t,
}: {
  room: string;
  review: ScionReviewDetail;
  onComment: (id: number) => void;
  t: TranslateFn;
}) {
  const [path, setPath] = useState("");
  const [search, setSearch] = useState("");
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const [treeOpen, setTreeOpen] = useState(true);
  const [compact, setCompact] = useState(false);
  const [split, setSplit] = useState(true);
  const panel = useRef<HTMLDivElement>(null);
  const { number, revision } = review;
  const queryKey = ["scion-review-diff", room, number, revision];
  const files = useQuery({
    queryKey,
    queryFn: ({ signal }) => scionReviewDiff(room, number, revision, "", signal),
    retry: false,
    staleTime: Infinity,
  });
  const changes = useMemo(() => files.data?.files ?? [], [files.data?.files]);
  const selected = changes.find((file) => file.path === path) ?? changes[0];
  const selectedPath = selected?.path ?? "";
  const diff = useQuery({
    queryKey: [...queryKey, selectedPath],
    queryFn: ({ signal }) => scionReviewDiff(room, number, revision, selectedPath, signal),
    enabled: !!selectedPath,
    retry: false,
    staleTime: Infinity,
  });
  const filter = search.trim().toLowerCase();
  const entries = useMemo(() => {
    const matches = changes.filter((file) => file.path.toLowerCase().includes(filter));
    return buildVisibleWorkspaceEntries(reviewFileEntries(matches), filter ? {} : collapsed);
  }, [changes, collapsed, filter]);
  const byPath = new Map(changes.map((file) => [file.path, file]));
  const comments = (review.comments ?? []).filter(
    (comment) => comment.path === selectedPath && !comment.deleted && !comment.minimized,
  );
  const showTree = compact ? !treeOpen : treeOpen;

  useEffect(() => {
    const element = panel.current;
    if (!element || !window.ResizeObserver) return;
    const observer = new ResizeObserver(([entry]) => setCompact(entry.contentRect.width < 780));
    observer.observe(element);
    return () => observer.disconnect();
  }, [selectedPath]);

  function error(retry: () => void) {
    return (
      <div className={shared.actions} role="alert">
        {t("scionReviewLoadFailed")}
        <Button size="sm" variant="secondaryGray" onClick={retry}>
          {t("retry")}
        </Button>
      </div>
    );
  }

  function select(file: ScionReviewFile) {
    setPath(file.path);
    if (compact) setTreeOpen(true);
  }

  if (files.isError) return error(() => void files.refetch());
  if (files.isLoading) return <p role="status">{t("scionWorking")}</p>;
  if (!selected) return <p className={shared.empty}>{t("scionReviewNoFiles")}</p>;
  return (
    <div className={styles.files} ref={panel} data-tree={showTree} data-compact={compact}>
      <div className={styles.toolbar}>
        <IconButton
          size="sm"
          variant="tertiaryGray"
          icon={showTree ? <PanelLeftClose size={16} /> : <PanelLeftOpen size={16} />}
          label={t(showTree ? "scionHideFileTree" : "scionShowFileTree")}
          title={t(showTree ? "scionHideFileTree" : "scionShowFileTree")}
          aria-expanded={showTree}
          onClick={() => setTreeOpen(!treeOpen)}
        />
        <span>{t("scionReviewFileCount", { n: changes.length })}</span>
        {!compact && (
          <SegmentedControl
            size="sm"
            label={t("scionReviewDiffLayout")}
            value={split ? "split" : "unified"}
            onChange={(value) => setSplit(value === "split")}
            options={[
              { value: "split", label: t("scionReviewSplit") },
              { value: "unified", label: t("scionReviewUnified") },
            ]}
          />
        )}
      </div>
      {showTree && (
        <nav aria-label={t("scionReviewFiles")} className={styles.tree}>
          <div className={shared.searchField}>
            <Search size={15} aria-hidden="true" />
            <TextInput
              size="sm"
              aria-label={t("scionReviewFilterFiles")}
              placeholder={t("scionReviewFilterFiles")}
              value={search}
              onChange={(event) => setSearch(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Escape" && search && !event.nativeEvent.isComposing) {
                  event.stopPropagation();
                  setSearch("");
                }
              }}
            />
            {search && (
              <IconButton
                size="sm"
                variant="tertiaryGray"
                label={t("scionClearSearch")}
                icon={<X size={14} />}
                onClick={() => setSearch("")}
              />
            )}
          </div>
          <div className={styles.treeRows}>
            {entries.length === 0 && <p role="status">{t("scionReviewNoFileMatch")}</p>}
            {entries.map((entry) => {
              const file = byPath.get(entry.path);
              const indent = Math.min(entry.depth ?? 0, 8) * 12 + 6;
              const open = !!filter || !collapsed[entry.path];
              const Icon = file?.status === "A" ? FilePlus : file?.status === "D" ? FileMinus : FileDiff;
              return (
                <button
                  key={entry.path}
                  type="button"
                  aria-label={entry.path}
                  title={entry.path}
                  aria-current={file && entry.path === selectedPath ? "true" : undefined}
                  aria-expanded={file ? undefined : open}
                  style={{ paddingInlineStart: indent }}
                  onClick={() => (file ? select(file) : setCollapsed({ ...collapsed, [entry.path]: open }))}
                >
                  {file ? (
                    <Icon size={16} data-change={file.status} aria-hidden="true" />
                  ) : (
                    <>
                      <ChevronRight size={14} aria-hidden="true" />
                      <Folder size={16} aria-hidden="true" />
                    </>
                  )}
                  <span>{entry.name}</span>
                </button>
              );
            })}
          </div>
        </nav>
      )}
      {(!compact || !showTree) && (
        <div className={styles.file}>
          <div className={styles.fileHeading}>
            <span data-change={selected.status}>{selected.status}</span>
            <strong>{selectedPath}</strong>
            {!!comments.length && (
              <Button size="sm" variant="tertiaryGray" onClick={() => onComment(comments[0].id)}>
                <MessageCircle size={15} aria-hidden="true" />
                {t("scionCommentCountLabel", { n: comments.length })}
              </Button>
            )}
          </div>
          {diff.isError ? (
            error(() => void diff.refetch())
          ) : diff.isLoading ? (
            <p role="status">{t("scionWorking")}</p>
          ) : (
            <ScionReviewPatch
              key={selectedPath}
              file={diff.data?.files?.[0] ?? selected}
              split={split && !compact}
              t={t}
            />
          )}
        </div>
      )}
    </div>
  );
}
