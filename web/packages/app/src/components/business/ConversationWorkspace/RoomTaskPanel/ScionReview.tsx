import { useState } from "react";
import { useQuery, useQueryClient, useMutation } from "@tanstack/react-query";
import { Button, Combobox } from "@/components/ui";
import type { WorkspaceTask } from "@/models/tasks";
import type { TranslateFn } from "@/models/conversations";
import { openScionReview, scionRefs } from "@/api/scionRooms";
import styles from "./ScionPlan.module.css";

export function ScionReview({ task, url, t }: { task: WorkspaceTask; url: string; t: TranslateFn }) {
  const [open, setOpen] = useState(false);
  const [target, setTarget] = useState("");
  const client = useQueryClient();
  const room = task.room_id;
  const refs = useQuery({
    queryKey: ["scion-refs", room],
    queryFn: ({ signal }) => scionRefs(room, signal),
    enabled: open,
    retry: false,
  });
  const destination = target || refs.data?.default_branch || "";
  const options = (refs.data?.branches ?? []).filter((b) => b.name !== task.scion_branch);
  const mutation = useMutation({
    mutationFn: () => openScionReview(room, task.id, task.scion_commit!, destination),
    onSuccess: () => client.invalidateQueries({ queryKey: ["workspace", "room-tasks", room] }),
  });
  const number = task.scion_review || mutation.data?.scion_review;
  if (number)
    return (
      <a href={url + "/reviews/" + number} target="_blank" rel="noreferrer">
        Review #{number} → {task.scion_review_target || mutation.data?.scion_review_target}
      </a>
    );
  if (!open)
    return (
      <div>
        <Button size="sm" variant="secondaryGray" onClick={() => setOpen(true)}>
          {t("scionReview")}
        </Button>
      </div>
    );
  return (
    <div className={styles.approve}>
      <p>{t("scionReviewHint")}</p>
      <Combobox
        size="sm"
        value={destination}
        disabled={refs.isFetching || mutation.isPending}
        triggerProps={{ "aria-label": t("scionTarget") }}
        searchPlaceholder={t("scionTarget")}
        options={options.map((b) => ({ value: b.name, label: b.name }))}
        onValueChange={setTarget}
      />
      <div className={styles.actions}>
        <Button
          size="sm"
          variant="primary"
          disabled={
            mutation.isPending || refs.isFetching || refs.isError || !options.some((b) => b.name === destination)
          }
          onClick={() => mutation.mutate()}
        >
          {t(mutation.isPending ? "scionWorking" : "scionReviewConfirm")}
        </Button>
        <Button
          size="sm"
          variant="tertiaryGray"
          disabled={mutation.isPending}
          onClick={() => {
            setOpen(false);
            mutation.reset();
          }}
        >
          {t("cancel")}
        </Button>
      </div>
      {(refs.isError || mutation.isError) && <p role="alert">{t("scionReviewFailed")}</p>}
    </div>
  );
}
