import messageLayoutStyles from "@/components/business/ConversationPane/MessageLayout.module.css";
import slashPickerStyles from "./SlashPicker.module.css";
import mentionPickerStyles from "./MentionPicker.module.css";
import { slashCommandLabel, slashCommandDisplayDescription, type SkillContinuation } from "@/models/slashCommands";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { BoxIcon, TerminalIcon } from "lucide-react";
import { ConnectorLogo } from "../ConnectorLogo/ConnectorLogo";
import type { TranslateFn } from "@/models/conversations";
import { Button } from "@/components/ui";
import type { SlashPickerCandidate } from "@/models/slashCommands";

export type SlashPickerProps = {
  continuation?: SkillContinuation;
  activeIndex?: number;
  candidates?: SlashPickerCandidate[];
  className?: string;
  loading?: boolean;
  onSelect: (name: string) => void;
  t: TranslateFn;
};

export function SlashPicker({
  continuation,
  candidates = [],
  activeIndex = 0,
  loading = false,
  className = "",
  t,
  onSelect,
}: SlashPickerProps) {
  const listRef = useRef<HTMLDivElement>(null);
  const sentinelRef = useRef<HTMLDivElement>(null);
  const [scrollTop, setScrollTop] = useState(0);
  const rowHeight = 40;
  const rowGap = 4;
  const rowStride = rowHeight + rowGap;
  const start = Math.max(0, Math.floor(scrollTop / rowStride) - 4);
  const end = Math.min(candidates.length, start + 24);
  useLayoutEffect(() => {
    if (listRef.current) listRef.current.scrollTop = 0;
    setScrollTop(0);
  }, [continuation?.scope]);
  useLayoutEffect(() => {
    const list = listRef.current;
    if (list && list.scrollTop > Math.max(0, candidates.length * rowStride - rowGap - list.clientHeight)) {
      list.scrollTop = Math.max(0, candidates.length * rowStride - rowGap - list.clientHeight);
      setScrollTop(list.scrollTop);
    }
  }, [candidates.length, rowStride]);
  useLayoutEffect(() => {
    const list = listRef.current;
    if (!list) return;
    const top = activeIndex * rowStride;
    if (top < list.scrollTop) list.scrollTop = top;
    else if (top + rowHeight > list.scrollTop + list.clientHeight) list.scrollTop = top + rowHeight - list.clientHeight;
    setScrollTop(list.scrollTop);
  }, [activeIndex, rowStride]);
  useEffect(() => {
    const sentinel = sentinelRef.current;
    if (
      !sentinel ||
      !continuation?.hasMore ||
      continuation.loading ||
      continuation.failed ||
      typeof IntersectionObserver === "undefined"
    )
      return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) void continuation.loadMore();
      },
      { root: listRef.current, rootMargin: "88px" },
    );
    observer.observe(sentinel);
    return () => observer.disconnect();
  }, [continuation]);

  return (
    <div
      ref={listRef}
      onScroll={(event) => setScrollTop(event.currentTarget.scrollTop)}
      className={`mention-picker ${mentionPickerStyles["mention-picker"]} ${slashPickerStyles["slash-picker"]} ${className}`.trim()}
      role="listbox"
    >
      {!loading && !continuation?.failed && candidates.length === 0 ? (
        <div className={slashPickerStyles["slash-picker-empty"]}>{t("slashPickerEmpty")}</div>
      ) : null}
      <div aria-hidden="true" style={{ height: start * rowStride, flexShrink: 0 }} />
      {candidates.slice(start, end).map((candidate, visibleIndex) => {
        const name = candidate.type === "command" ? slashCommandLabel(candidate.name, t) : candidate.name;
        const description =
          candidate.type === "command"
            ? slashCommandDisplayDescription(candidate.name, candidate.description, t)
            : candidate.description;
        return (
          <button
            key={`${candidate.type}:${candidate.name}`}
            style={{
              height: rowHeight,
              minHeight: rowHeight,
              flexShrink: 0,
              marginBlockEnd: visibleIndex + start < candidates.length - 1 ? rowGap : 0,
            }}
            aria-posinset={visibleIndex + start + 1}
            aria-setsize={continuation?.hasMore ? -1 : candidates.length}
            disabled={candidate.disabled}
            title={[name, candidate.disabled ? t("slashManagerOnly") : description].filter(Boolean).join(" · ")}
            role="option"
            aria-selected={visibleIndex + start === activeIndex}
            className={`${mentionPickerStyles["mention-option"]} ${slashPickerStyles["slash-option"]} ${candidate.type === "command" ? "command-option" : "skill-slash-option"} ${visibleIndex + start === activeIndex ? "active" : ""}`}
            onMouseDown={(event) => {
              event.preventDefault();
              if (!candidate.disabled) onSelect(candidate.name);
            }}
          >
            <span className={slashPickerStyles["slash-option-mark"]} aria-hidden="true">
              {candidate.type === "command" ? (
                <TerminalIcon size={18} strokeWidth={1.8} />
              ) : (
                <ConnectorLogo name={candidate.name} fallback={<BoxIcon size={18} strokeWidth={1.8} />} />
              )}
            </span>
            <div className={slashPickerStyles["slash-option-copy"]}>
              <span className={`message-author ${messageLayoutStyles["message-author"]}`}>
                {name}
                {candidate.disabled ? ` (${t("slashManagerOnly")})` : ""}
              </span>
              {description && !candidate.disabled ? (
                <span className={slashPickerStyles["slash-option-description"]}>{description}</span>
              ) : null}
            </div>
            <span className={slashPickerStyles["slash-option-kind"]}>
              {candidate.type === "command" ? t("slashPickerCommandKind") : t("slashPickerSkillKind")}
            </span>
          </button>
        );
      })}
      <div
        aria-hidden="true"
        style={{ height: Math.max(0, (candidates.length - end) * rowStride - rowGap), flexShrink: 0 }}
      />
      <div ref={sentinelRef}>
        {continuation?.failed ? (
          <div role="alert">
            {t("resourceLoadFailed")}{" "}
            <Button variant="tertiaryGray" size="sm" onClick={continuation.retry}>
              {t("retry")}
            </Button>
          </div>
        ) : null}
        {loading || continuation?.loading ? (
          <div className={slashPickerStyles["slash-picker-empty"]} role="status">
            {t("slashPickerLoading")}
          </div>
        ) : null}
        {continuation?.hasMore && !continuation.failed ? (
          <Button
            variant="tertiaryGray"
            size="sm"
            loading={continuation.loading}
            loadingLabel={t("resourceLoading")}
            onClick={() => void continuation.loadMore()}
          >
            {t("resourceLoadMore")}
          </Button>
        ) : null}
      </div>
    </div>
  );
}
