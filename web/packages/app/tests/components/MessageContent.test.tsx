import testMessageContentStyles from "@/components/business/MessageContent/MessageContent.module.css";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MessageContent } from "@/components/business/MessageContent";
import type { MessageAttachment } from "@/models/attachments";
import {
  ACTION_REBUILD_MANAGER,
  AgentActivityMsgTypes,
  CSGCLAW_AGENT_ACTIVITY_TYPE,
  CSGCLAW_ACTION_CARD_TYPE,
  CSGCLAW_NOTIFY_CARD_TYPE,
} from "@/shared/constants/messages";

const t = (key: string) => key;

describe("MessageContent", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders an animated three-dot indicator for blank turn placeholders", () => {
    render(<MessageContent content={"\u200b"} />);

    const indicator = screen.getByLabelText("Waiting for response");
    expect(indicator).toHaveClass(testMessageContentStyles["message-loading-dots"]);
    expect(indicator.querySelectorAll(`.${testMessageContentStyles["message-loading-dot"]}`)).toHaveLength(3);
    expect(screen.queryByText("\u200b")).not.toBeInTheDocument();
  });

  it("does not treat an empty attachment-only message body as a working placeholder", () => {
    const { container } = render(<MessageContent content="" />);

    expect(screen.queryByLabelText("Waiting for response")).not.toBeInTheDocument();
    expect(container.querySelector(".message-content")).toBeEmptyDOMElement();
  });

  it("renders sanitized markdown links with safe external-link attributes", () => {
    render(<MessageContent content={'Open [docs](https://example.com/docs)<script>alert("xss")</script>'} />);

    const link = screen.getByRole("link", { name: "docs" });
    expect(link).toHaveAttribute("href", "https://example.com/docs");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(document.querySelector("script")).toBeNull();
  });

  it.each([false, true])("updates inline images as message attachments arrive (turn progress: %s)", (withProgress) => {
    const content = "![飞书授权二维码](feishu-im-auth-qrcode.png)";
    const attachment: MessageAttachment = {
      id: "qr-image",
      name: "feishu-im-auth-qrcode.png",
      kind: "image",
      media_type: "image/png",
      size_bytes: 42,
      sha256: "image-sha",
      created_at: "2026-11-09T00:00:00Z",
      download_url: "/api/v1/attachments/qr-image?token=image-token",
    };
    const message = {
      id: "message-qr",
      metadata: withProgress
        ? {
            csgclaw: {
              turn_progress: {
                id: "turn-qr",
                revision: 1,
                status: "completed",
                started_at: "2026-11-09T00:00:00Z",
                ended_at: "2026-11-09T00:00:01Z",
                items: [],
              },
            },
          }
        : undefined,
    };
    const base = document.createElement("base");
    base.href = "/v1/sandboxes/csgship-test/";
    document.head.prepend(base);
    try {
      const { rerender } = render(<MessageContent content={content} message={message} t={t} />);
      expect(screen.getByRole("img", { name: "飞书授权二维码" })).toHaveAttribute("src", attachment.name);

      rerender(<MessageContent content={content} message={{ ...message, attachments: [attachment] }} t={t} />);
      const image = screen.getByRole("img", { name: "飞书授权二维码" }) as HTMLImageElement;
      expect(image).toHaveAttribute("src", "api/v1/attachments/qr-image?token=image-token");
      expect(new URL(image.src).pathname).toBe("/v1/sandboxes/csgship-test/api/v1/attachments/qr-image");

      rerender(<MessageContent content={content} message={{ ...message, attachments: [] }} t={t} />);
      expect(screen.getByRole("img", { name: "飞书授权二维码" })).toHaveAttribute("src", attachment.name);
    } finally {
      base.remove();
    }
  });

  it("shows long replies in full, including code and the final paragraph", () => {
    const code = Array.from({ length: 24 }, (_, index) => `const item${index} = "line ${index}";`).join("\n");
    const content = `# 结果\n\n${"说明文字".repeat(150)}\n\n\`\`\`ts\n${code}\n\`\`\`\n\n最后一段`;
    const { container } = render(<MessageContent content={content} agentFormatting t={t} />);
    expect(screen.getByRole("heading", { name: "结果" })).toBeVisible();
    expect(container.querySelector("pre")?.textContent).toContain("line 23");
    expect(screen.getByText("最后一段")).toBeVisible();
    expect(screen.queryByRole("button", { name: /messageLong/ })).toBeNull();
    expect(container.querySelector(".message-content")).not.toHaveStyle({ overflow: "hidden" });
  });

  it("renders image-only and mixed Markdown replies", () => {
    const image = "![diagram](https://example.com/image.png)";
    const { rerender } = render(<MessageContent content={image} t={t} />);
    expect(screen.getByRole("img", { name: "diagram" })).toHaveAttribute("src", "https://example.com/image.png");
    rerender(<MessageContent content={`${image}\n\n${"图片说明文字".repeat(40)}`} t={t} />);
    expect(screen.getByRole("img", { name: "diagram" })).toBeVisible();
    expect(screen.getByText("图片说明文字".repeat(40))).toBeVisible();
  });

  it("renders canonical slash command prefixes with the prompt outside the XML element", () => {
    render(
      <MessageContent
        content={
          '<slash-command name="use-skill" arg="skill-creator"></slash-command> create <review> skill <img src=x onerror=alert(1)>'
        }
      />,
    );

    expect(screen.getByText("/skill-creator")).toHaveClass("message-slash-token");
    expect(screen.getByText("create <review> skill <img src=x onerror=alert(1)>")).toHaveClass("slash-command-body");
    expect(document.querySelector("slash-command")).toBeNull();
    expect(document.querySelector("img")).toBeNull();
  });

  it("renders canonical new conversation commands as slash text", () => {
    render(
      <MessageContent content={'<slash-command name="new" arg="conversation"></slash-command> reset before rebuild'} />,
    );

    expect(screen.getByText("/new")).toHaveClass("message-slash-token");
    expect(screen.getByText("reset before rebuild")).toHaveClass("slash-command-body");
    expect(document.querySelector("slash-command")).toBeNull();
  });

  it("renders canonical slash command mentions in history with mention and slash highlight classes", () => {
    render(
      <MessageContent
        content={'<slash-command name="use-skill" arg="basics"></slash-command> <at user_id="u-manager">manager</at>'}
      />,
    );

    expect(screen.getByText("/basics")).toHaveClass("message-slash-token");
    expect(screen.getByText("@manager")).toHaveClass("message-mention");
  });

  it("renders action cards and invokes the selected action with message context", async () => {
    const user = userEvent.setup();
    const onAction = vi.fn();
    const message = { id: "message-1" };

    render(
      <MessageContent
        content={JSON.stringify({
          actions: [
            { id: ACTION_REBUILD_MANAGER, label: "Rebuild manager", style: "danger" },
            { id: "ignored-action", label: "Ignored" },
          ],
          badge: "Required",
          title: "Manager needs rebuild",
          type: CSGCLAW_ACTION_CARD_TYPE,
        })}
        message={message}
        onAction={onAction}
      />,
    );

    expect(screen.getByText("Manager needs rebuild")).toBeInTheDocument();
    expect(screen.getByText("Required")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Ignored" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Rebuild manager" }));

    expect(onAction).toHaveBeenCalledTimes(1);
    expect(onAction).toHaveBeenCalledWith(
      expect.objectContaining({
        id: ACTION_REBUILD_MANAGER,
        label: "Rebuild manager",
        style: "danger",
      }),
      message,
    );
  });

  it("disables the busy action and shows action feedback for the matching message", () => {
    render(
      <MessageContent
        actionBusy="message-1:rebuild-manager"
        actionFeedback={{ key: "message-1:rebuild-manager", message: "Recreating Manager...", tone: "info" }}
        content={JSON.stringify({
          actions: [{ id: ACTION_REBUILD_MANAGER, label: "Rebuild manager" }],
          title: "Manager needs rebuild",
          type: CSGCLAW_ACTION_CARD_TYPE,
        })}
        message={{ id: "message-1" }}
        onAction={vi.fn()}
      />,
    );

    const button = screen.getByRole("button");
    expect(button).toBeDisabled();
    expect(button).toHaveTextContent("...");
    expect(screen.getByText("Recreating Manager...")).toHaveClass("info");
  });

  it("shows successful action feedback for the matching message", () => {
    render(
      <MessageContent
        actionFeedback={{ key: "message-1:rebuild-manager", message: "Manager recreated.", tone: "success" }}
        content={JSON.stringify({
          actions: [{ id: ACTION_REBUILD_MANAGER, label: "Rebuild manager" }],
          title: "Manager needs rebuild",
          type: CSGCLAW_ACTION_CARD_TYPE,
        })}
        message={{ id: "message-1" }}
        onAction={vi.fn()}
      />,
    );

    expect(screen.getByRole("status")).toHaveTextContent("Manager recreated.");
    expect(screen.getByText("Manager recreated.")).toHaveClass("success");
  });

  it("renders notifier cards as structured content", () => {
    render(
      <MessageContent
        content={JSON.stringify({
          type: CSGCLAW_NOTIFY_CARD_TYPE,
          title: "GitHub · Pull request",
          badge: "opened",
          link: "https://github.com/acme/app/pull/1",
          meta: [{ label: "Branch", value: "feature -> main" }],
          raw: '{"action":"opened"}',
        })}
      />,
    );

    expect(screen.getByText("GitHub · Pull request")).toBeInTheDocument();
    expect(screen.getByText("opened")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open link" })).toHaveAttribute(
      "href",
      "https://github.com/acme/app/pull/1",
    );
    expect(screen.getByText("Branch")).toBeInTheDocument();
    expect(screen.getByText("feature -> main")).toBeInTheDocument();
  });

  it("keeps Codex legacy tool feedback in markdown form", () => {
    render(
      <MessageContent
        content={`🔧 \`read_file\`
\`\`\`json
{"path":"README.md"}
\`\`\``}
      />,
    );

    expect(screen.getByText("read_file")).toBeInTheDocument();
    expect(screen.queryByText("查看原始 JSON · 1 个字段")).not.toBeInTheDocument();
  });

  it("shows Codex tool progress and reveals its input on request", async () => {
    render(
      <MessageContent
        content={JSON.stringify({
          type: CSGCLAW_AGENT_ACTIVITY_TYPE,
          channel: "csgclaw",
          sender: "u-codex",
          content: {
            msgtype: AgentActivityMsgTypes.tool,
            body: "Running tool",
            tool: {
              id: "tool-1",
              input_summary: '{"cmd":"go test ./internal/runtime/codex"}',
              kind: "execute",
              status: "running",
              title: "Run shell command",
            },
          },
        })}
      />,
    );

    const step = screen.getByRole("button", { name: "Step 1: Run commands · Running" });
    expect(step).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText(/go test/)).not.toBeInTheDocument();
    await userEvent.click(step);
    expect(screen.getByText(/go test/)).toBeInTheDocument();
  });

  const legacyToolMarkdown = [
    "🔧 `exec_command`",
    "```json",
    '{"command":"example command","stdout":"example output","stderr":"example warning"}',
    "```",
  ].join("\n");

  it("preserves user Markdown that resembles legacy tool output in the activity panel", () => {
    const { container } = render(
      <MessageContent
        content={legacyToolMarkdown}
        message={{ id: "user-message", sender_id: "user-admin" }}
        showTurnProgress={false}
      />,
    );

    expect(screen.getByText("exec_command")).toBeInTheDocument();
    expect(container.querySelector("pre code")).toHaveTextContent(
      '{"command":"example command","stdout":"example output","stderr":"example warning"}',
    );
    expect(screen.queryByRole("region", { name: "Output" })).not.toBeInTheDocument();
  });

  it("folds legacy tool commands and output for a confirmed Agent message", async () => {
    render(
      <MessageContent
        content={legacyToolMarkdown}
        message={{ id: "agent-message", sender_id: "agent-example" }}
        allowLegacyToolFormat
      />,
    );

    expect(screen.queryByText("example command")).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Output" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Run commands/ }));
    expect(screen.getByText("example command")).toBeVisible();
    expect(screen.getByRole("region", { name: "Output" })).toHaveTextContent("example output");
  });

  it("folds tool details with explicit delivery metadata without a resolved Agent", async () => {
    render(
      <MessageContent
        content={legacyToolMarkdown}
        message={{ id: "tool-message", metadata: { codex: { delivery_kind: "tool" } } }}
      />,
    );

    expect(screen.queryByRole("region", { name: "Output" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Run commands/ }));
    expect(screen.getByRole("region", { name: "Output" })).toHaveTextContent("example output");
  });

  it("renders Codex permission buttons and posts decisions", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ id: "perm-1", status: "allowed" }), {
        headers: { "Content-Type": "application/json" },
        status: 200,
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    render(
      <MessageContent
        content={JSON.stringify({
          type: CSGCLAW_AGENT_ACTIVITY_TYPE,
          channel: "csgclaw",
          sender: "u-codex",
          content: {
            msgtype: AgentActivityMsgTypes.action,
            body: "Codex wants permission",
            action: {
              id: "perm-1",
              kind: "permission",
              options: [
                { id: "once", kind: "allow_once", label: "Allow once" },
                { id: "always", kind: "allow_always", label: "Allow always" },
                { id: "reject", kind: "reject_once", label: "Reject" },
              ],
              status: "pending",
              title: "Run shell command",
            },
          },
        })}
      />,
    );

    expect(screen.getByText("Permission request")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Allow always \(this agent\)/ })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Allow once/ }));

    expect(fetchMock).toHaveBeenCalledWith(
      "api/v1/channels/csgclaw/activities/perm-1:decide",
      expect.objectContaining({
        body: JSON.stringify({ option_id: "once" }),
        method: "POST",
      }),
    );
    expect(await screen.findByText("Allowed")).toBeInTheDocument();
    vi.unstubAllGlobals();
  });
});
