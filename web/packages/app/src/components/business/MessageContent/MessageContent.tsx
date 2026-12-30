import messageContentStyles from "./MessageContent.module.css";
import { bindMessageSource } from "@/models/messageSelection";
import { ResourceTag } from "@/components/business/ResourceTag";
import { messageResources, resourceKey } from "@/models/conversationResources";
import { ModelRetryStatus, StandaloneToolStep, TurnFailure, TurnProgress } from "@/components/business/TurnProgress";
import { createTranslator } from "@/shared/i18n";
import { parseTurnProgress, progressActive } from "@/models/turnProgress";
import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { LongMessageCollapse } from "./LongMessageCollapse";
import { ActionCard } from "./ActionCard";
import { AgentActivityCard } from "./AgentActivityCard";
import { CitationSources } from "./CitationSources";
import { renderMarkdownWithCitations } from "./markdown";
import { SlashCommandCard } from "./SlashCommandCard";
import { parseSlashCommand } from "./slashCommands";
import { StructuredMessageCard } from "./StructuredMessageCard";
import { parseStructuredMessage } from "./structuredMessages";
import type { ActionCardPayload, MessageContentProps } from "./types";
import { mentionMarkupPattern, escapeHTML } from "./mentions";
import { renderMessageMention } from "./messageMentionMarkup";
import {
  hasAgentActivityMetadata,
  parseAgentActivity,
  parseDeliveryCommand,
  parseMessageActivityCommand,
} from "@/models/agentActivity";
import { AgentActivityMsgTypes } from "@/shared/constants/messages";
import { prepareMermaidBlocks, renderMermaidBlocks } from "./mermaid";
import { useStreamingText } from "./useStreamingText";
import { messageDisplayContent } from "./messageDisplayContent";
import "./MessageContent.css";

export const MessageContent = memo(function MessageContent(props: MessageContentProps) {
  const { t, onCitationSelect } = props;
  const renderProgressText = useCallback(
    (content: string, streaming: boolean) => (
      <MessageBody content={content} streaming={streaming} t={t} onCitationSelect={onCitationSelect} />
    ),
    [t, onCitationSelect],
  );
  const progress = parseTurnProgress(props.message);
  const streaming = progress?.status === "running" && !progress.private_output;
  const hasAnswer = Boolean(props.content?.replace(/\u200b/g, "").trim());
  if (progress && props.t && props.showTurnProgress !== false) {
    return (
      <TurnProgress
        progress={progress}
        videoMessages={props.videoMessages}
        headerControls={props.progressControls?.header}
        controls={props.progressControls?.footer}
        t={props.t}
        answer={hasAnswer ? <MessageBody {...props} diagnosticText streaming={streaming} /> : null}
        renderText={renderProgressText}
      />
    );
  }
  const resources = messageResources(props.message?.metadata);
  return (
    <>
      {progress &&
      t &&
      progressActive(progress) &&
      (progress.model_request?.state === "retrying" || progress.model_request?.state === "queued") ? (
        <ModelRetryStatus status={progress.model_request} controls={props.progressControls?.header} t={t} />
      ) : null}
      {progress && t ? <TurnFailure progress={progress} t={t} /> : null}
      {resources.length ? (
        <div className="flex flex-wrap gap-2" aria-label={t?.("composerAddResources")}>
          {resources.map((resource) => (
            <ResourceTag key={resourceKey(resource)} resource={resource} />
          ))}
        </div>
      ) : null}
      {!progress || hasAnswer ? <MessageBody {...props} diagnosticText streaming={streaming} /> : null}
    </>
  );
});

function MessageBody({
  agentFormatting = false,
  agentReport = false,
  chatTypography = false,
  collapsible = false,
  copyContent,
  allowLegacyToolFormat = false,
  content,
  diagnosticText = false,
  message,
  actionBusy,
  actionFeedback,
  onAction,
  onCitationSelect,
  onQuestionSelect,
  streaming = false,
  t,
}: MessageContentProps & { diagnosticText?: boolean; streaming?: boolean }) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const [activeCitationID, setActiveCitationID] = useState<string | null>(null);
  const blankTurnPlaceholder = isBlankTurnPlaceholder(content);
  const activity = useMemo(
    () => (blankTurnPlaceholder ? null : parseAgentActivity(message ?? content)),
    [blankTurnPlaceholder, content, message],
  );
  const resolvedQuestion =
    hasAgentActivityMetadata(message) &&
    activity?.content.msgtype === AgentActivityMsgTypes.question &&
    activity.content.question?.status !== "pending";
  const slashCommand = useMemo(() => (activity ? null : parseSlashCommand(content)), [activity, content]);
  const slashCommandText = useMemo(() => renderSlashCommandText(slashCommand), [slashCommand]);
  const structured = useMemo(
    () => (activity || slashCommandText ? null : parseStructuredMessage(content)),
    [activity, content, slashCommandText],
  );
  const fullContent = messageDisplayContent(content, message?.metadata, t);
  const displayContent = useStreamingText(fullContent, streaming);
  // While a reply streams, the animation can lag behind the final text. Bind
  // the source to what is actually on screen so a selection cannot copy
  // characters that have not appeared yet. Once settled, copy the untouched
  // source again (including syntax that Markdown does not display).
  const sourceContent = streaming ? displayContent : (copyContent ?? content ?? "");
  const formatAgent = agentReport || agentFormatting;
  const applyChatTypography = chatTypography || formatAgent;
  const rendered = useMemo(
    () =>
      renderMarkdownWithCitations(
        displayContent,
        (title) => {
          const translated = t?.("citationLinkLabel", { title });
          return translated && translated !== "citationLinkLabel" ? translated : `查看引用：${title}`;
        },
        message?.attachments,
        message?.mentions,
        agentReport,
        formatAgent,
      ),
    [agentReport, displayContent, formatAgent, message?.attachments, message?.mentions, t],
  );
  const markup = useMemo(
    () => ((activity && !resolvedQuestion) || slashCommandText || structured ? "" : rendered.html),
    [activity, rendered.html, resolvedQuestion, slashCommandText, structured],
  );
  const markdownHTML = useMemo(() => ({ __html: markup }), [markup]);

  useEffect(() => {
    const container = containerRef.current;
    if (!container) {
      return undefined;
    }

    const diagrams = prepareMermaidBlocks(container);
    // Keep short snippets out of the tab order, including after the pane is resized.
    const regions = container.querySelectorAll<HTMLElement>(`pre, .${messageContentStyles.tableScroll}`);
    const updateTabStops = () => {
      for (const region of regions) {
        if (region.scrollWidth > region.clientWidth || region.scrollHeight > region.clientHeight) {
          region.tabIndex = 0;
        } else {
          region.removeAttribute("tabindex");
        }
      }
    };
    const observer =
      regions.length && typeof ResizeObserver !== "undefined" ? new ResizeObserver(updateTabStops) : undefined;
    regions.forEach((region) => observer?.observe(region));
    updateTabStops();

    let cancelled = false;
    renderMermaidBlocks(diagrams)?.catch((error) => {
      if (!cancelled) {
        console.warn("Failed to render Mermaid diagram", error);
      }
    });

    return () => {
      observer?.disconnect();
      cancelled = true;
    };
  }, [markup, collapsible, streaming]);

  if (blankTurnPlaceholder) {
    return (
      <span className={messageContentStyles["message-loading-dots"]} role="status" aria-label="Waiting for response">
        <span className={messageContentStyles["message-loading-dot"]} aria-hidden="true" />
        <span className={messageContentStyles["message-loading-dot"]} aria-hidden="true" />
        <span className={messageContentStyles["message-loading-dot"]} aria-hidden="true" />
      </span>
    );
  }

  if (activity && !resolvedQuestion) {
    return <AgentActivityCard activity={activity} onQuestionSelect={onQuestionSelect} t={t} />;
  }

  const parseCommand = allowLegacyToolFormat ? parseMessageActivityCommand : parseDeliveryCommand;
  const command = message && parseCommand({ content: fullContent, metadata: message.metadata });
  if (command) {
    return (
      <StandaloneToolStep
        tool={{
          name: "exec",
          actions: ["execute"],
          status: command.output ? "completed" : "",
          command: command.command,
          output: command.output,
        }}
        t={t ?? createTranslator("en")}
      />
    );
  }

  if (slashCommandText) {
    return <div className="message-content" dangerouslySetInnerHTML={{ __html: slashCommandText }} />;
  }

  if (slashCommand) {
    return <SlashCommandCard command={slashCommand} />;
  }

  if (structured) {
    if ("kind" in structured && structured.kind === "action_card") {
      return (
        <ActionCard
          t={t}
          data={structured as ActionCardPayload}
          message={message}
          busyKey={actionBusy}
          feedback={actionFeedback}
          onAction={onAction}
        />
      );
    }
    return <StructuredMessageCard data={structured} />;
  }

  const markdown = (
    <div
      ref={rendered.cited.length ? undefined : containerRef}
      data-diagnostic-response-text={diagnosticText || undefined}
      data-streaming-text={streaming || undefined}
      className={`message-content ${messageContentStyles.markdown}`}
      dangerouslySetInnerHTML={markdownHTML}
    />
  );

  const body = collapsible && !streaming && t ? <LongMessageCollapse t={t}>{markdown}</LongMessageCollapse> : markdown;
  const typographyContent = applyChatTypography ? (
    <div data-chat-typography className={messageContentStyles.chatBody}>
      {body}
    </div>
  ) : (
    body
  );
  const formattedContent = formatAgent ? (
    <div
      data-agent-formatting
      data-agent-source
      className={messageContentStyles.formatted}
      ref={(element) => bindMessageSource(element, sourceContent)}
    >
      {typographyContent}
    </div>
  ) : (
    typographyContent
  );

  const markdownContent = agentReport ? (
    <div data-agent-report className={messageContentStyles.report}>
      {formattedContent}
    </div>
  ) : (
    formattedContent
  );

  if (!rendered.cited.length) return markdownContent;

  return (
    <div
      ref={containerRef}
      className="message-citation-shell"
      onClick={(event) => {
        const button = citationButton(event.target);
        if (!button) return;
        const activeID = button.dataset.citationId || "";
        if (!rendered.byID.has(activeID)) return;
        if (onCitationSelect) {
          onCitationSelect({ activeID, anchor: button, cited: rendered.cited });
        } else {
          setActiveCitationID(activeID);
        }
      }}
    >
      {markdownContent}
      {!onCitationSelect ? (
        <CitationSources
          activeID={activeCitationID}
          cited={rendered.cited}
          onActiveChange={setActiveCitationID}
          t={t}
        />
      ) : null}
    </div>
  );
}

function citationButton(target: EventTarget | null): HTMLButtonElement | null {
  return target instanceof Element ? target.closest<HTMLButtonElement>("button[data-citation-id]") : null;
}

function isBlankTurnPlaceholder(content: string | null | undefined): boolean {
  return typeof content === "string" && content.includes("\u200b") && content.replace(/\u200b/g, "").trim() === "";
}

function renderSlashCommandText(command: ReturnType<typeof parseSlashCommand>): string {
  if (!command) {
    return "";
  }

  let prefix = "";
  if (command.name === "use-skill") {
    prefix = `<span class="message-slash-token">/${escapeHTML(command.arg)}</span>`;
  } else if (command.name === "new" && (command.arg === "" || command.arg === "conversation")) {
    prefix = '<span class="message-slash-token">/new</span>';
  }
  if (!prefix) {
    return "";
  }
  const body = renderSlashCommandBodyMarkup(command.body);
  return body ? `${prefix} ${body}` : prefix;
}

function renderSlashCommandBodyMarkup(body: string): string {
  if (!body) {
    return "";
  }

  let result = "";
  let cursor = 0;
  for (const match of body.matchAll(mentionMarkupPattern)) {
    const index = match.index || 0;
    result += escapeHTML(body.slice(cursor, index));
    const userID = match[1] || "";
    const userName = match[2] || "";
    result += renderMessageMention(userID, userName);
    cursor = index + match[0].length;
  }

  const safeBody = `${result}${escapeHTML(body.slice(cursor)).replace(/\n/g, "<br />")}`;
  return `<span class="slash-command-body">${safeBody}</span>`;
}
