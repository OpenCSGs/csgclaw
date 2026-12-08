import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, ExternalLink, FileText, Folder, GitBranch, RefreshCw } from "lucide-react";
import { Button, Combobox } from "@/components/ui";
import { scionBrowse, scionRefs } from "@/api/scionRooms";
import type { TranslateFn } from "@/models/conversations";
import { scionURL } from "@/models/scion";
import styles from "./ScionFiles.module.css";

type Props = { room: string; repo: string; t: TranslateFn };
export function ScionFiles({ room, repo, t }: Props) {
  const [branch, setBranch] = useState("");
  const [location, setLocation] = useState({ path: "", file: false });
  const refs = useQuery({
    queryKey: ["scion-refs", room],
    queryFn: ({ signal }) => scionRefs(room, signal),
    retry: false,
    refetchOnWindowFocus: false,
  });
  const branches = refs.data?.branches ?? [];
  const active = branch || refs.data?.default_branch || "";
  const revision = branches.find((b) => b.name === active)?.changeset || "";
  const { path, file } = location;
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
  const entries = data.data?.entries ?? [];
  return (
    <section className={styles.panel} aria-label={t("scionRepo")}>
      <div className={styles.bar}>
        <a href={url} target="_blank" rel="noreferrer">
          {repo}
        </a>
        <Button
          variant="tertiaryGray"
          size="sm"
          aria-label={t("scionRefresh")}
          disabled={refs.isFetching || data.isFetching}
          onClick={() => {
            void refs.refetch();
            if (revision) void data.refetch();
          }}
        >
          <RefreshCw size={15} />
        </Button>
      </div>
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
          <a href={source} title={t("scionSource")} target="_blank" rel="noreferrer">
            {revision.slice(0, 8)} <ExternalLink size={12} />
          </a>
        )}
      </div>
      {path && (
        <div className={styles.bar}>
          <Button
            variant="tertiaryGray"
            size="sm"
            aria-label={t("scionUp")}
            onClick={() => setLocation({ path: path.split("/").slice(0, -1).join("/"), file: false })}
          >
            <ArrowLeft size={16} />
          </Button>
          <code>{path}</code>
        </div>
      )}
      {refs.isError || data.isError ? (
        <p role="alert">{t("scionFailed")}</p>
      ) : refs.isLoading || data.isLoading ? (
        <p role="status">{t("scionWorking")}</p>
      ) : !revision ? (
        <p>{t("scionNoBranch")}</p>
      ) : file ? (
        <div className={styles.content}>
          {data.data?.binary || data.data?.content == null ? (
            <p>{t("scionBinary")}</p>
          ) : (
            <>
              {data.data.truncated && <p role="status">{t("scionTruncated")}</p>}
              <pre>{data.data.content}</pre>
            </>
          )}
        </div>
      ) : (
        <div className={styles.content}>
          {!entries.length && <p>{t("scionEmptyDir")}</p>}
          {entries.map((entry) => {
            const dir = ["dir", "directory", "tree"].includes(entry.kind);
            const Icon = dir ? Folder : FileText;
            return (
              <button
                key={entry.name}
                className={styles.entry}
                type="button"
                onClick={() => setLocation({ path: [path, entry.name].filter(Boolean).join("/"), file: !dir })}
              >
                <Icon size={16} />
                <span>{entry.name}</span>
              </button>
            );
          })}
        </div>
      )}
    </section>
  );
}
