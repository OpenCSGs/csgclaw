import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CircleCheck } from "lucide-react";
import { scionRefs, submitScionAttachments } from "@/api/scionRooms";
import { apiErrorCode } from "@/api/client";
import { QuoteIcon } from "@/components/business/Icons";
import { Button } from "@/components/ui";
import type { MessageAttachment } from "@/models/attachments";
import type { ComposerSegment } from "@/models/composer";
import type { TranslateFn } from "@/models/conversations";

type Props = {
  room: string;
  repository: string;
  message: string;
  branch?: string;
  images: MessageAttachment[];
  canSubmit: boolean;
  disabled: boolean;
  draft: ComposerSegment[];
  t: TranslateFn;
  onShowFiles: () => void;
  onCite: (item: MessageAttachment) => void;
};
export function RoomAttachments({
  room,
  repository,
  message,
  images,
  canSubmit,
  branch,
  disabled,
  draft,
  t,
  onShowFiles,
  onCite,
}: Props) {
  const client = useQueryClient();
  const refs = useQuery({
    queryKey: ["scion-refs", room],
    queryFn: ({ signal }) => scionRefs(room, signal),
    enabled: canSubmit && !branch,
    staleTime: 60000,
    retry: false,
  });
  const target = branch || refs.data?.default_branch || "";
  const queryKey = ["scion-submission", room, repository, message];
  const submit = useMutation({
    mutationFn: () => submitScionAttachments(room, repository, message, target),
    retry: false,
    onSuccess: (data) => {
      client.setQueryData(queryKey, data);
      void client.invalidateQueries({ queryKey: ["scion-refs", room] });
    },
  });
  const result = submit.data ?? client.getQueryData<{ branch: string; revision: string }>(queryKey);
  const error = apiErrorCode(submit.error);
  return (
    <div className="flex flex-wrap items-center gap-2 text-sm">
      {images.map((a) => {
        const selected = draft.some(
          (d) => d.type === "file" && d.reference.source === "attachment" && d.reference.attachment_id === a.id,
        );
        const label = t(selected ? "scionInDraft" : "scionCite");
        return (
          <Button
            key={a.id}
            variant="linkColor"
            size="sm"
            aria-label={label + " " + a.name}
            disabled={selected || disabled}
            onClick={() => onCite(a)}
          >
            <QuoteIcon size={14} />
            {images.length > 1 ? a.name + " · " : ""}
            {label}
          </Button>
        );
      })}
      {canSubmit &&
        (result ? (
          <>
            <span role="status" className="inline-flex items-center gap-1">
              <CircleCheck size={15} />
              {t("scionSubmitted")} · {result.branch} · {result.revision.slice(0, 7)}
            </span>
            <Button size="sm" variant="linkColor" onClick={onShowFiles}>
              {t("scionViewFiles")}
            </Button>
          </>
        ) : (
          <>
            {!target && refs.isError && <span role="alert">{t("scionFailed")}</span>}
            {submit.isError && (
              <span role="alert">
                {t(
                  error === "scion_access"
                    ? "scionExpired"
                    : error === "scion_conflict"
                      ? "scionFileConflict"
                      : error === "scion_size"
                        ? "scionFileLimit"
                        : error === "scion_offline"
                          ? "scionNoConnection"
                          : "scionSubmitFailed",
                )}
              </span>
            )}
            <Button
              size="sm"
              variant="secondaryGray"
              loading={submit.isPending}
              disabled={disabled || submit.isPending || (!target && !refs.isError)}
              onClick={() => {
                if (target) submit.mutate();
                else void refs.refetch();
              }}
            >
              {t(
                submit.isPending
                  ? "scionSubmitting"
                  : submit.isError || (!target && refs.isError)
                    ? "retry"
                    : "scionSubmit",
              )}
              {target && " · " + target}
            </Button>
          </>
        ))}
    </div>
  );
}
