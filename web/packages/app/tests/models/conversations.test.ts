import {
  agentMatchesUser,
  appendReplyToThreadView,
  applyIMEvent,
  removeAttachmentFromThreadView,
  appendMessageToData,
  buildUsersById,
  conversationThreadViews,
  formatConversationPreview,
  formatEventMessage,
  formatMessageTimestampParts,
  formatMessagePreviewText,
  splitMessagePreviewText,
  formatTime,
  feishuHumanParticipant,
  hasConnectedHumanChannel,
  humanConnectedChannels,
  isAgentRosterEvent,
  isToolCallMessage,
  latestAt,
  mergeRoomMetadataUpdateInData,
  removeUserFromData,
  resolveAgentForUser,
  roomInviteCandidates,
  sortConversations,
  THREAD_RELATION_TYPE,
  resolveConversationUser,
  resolveUserByLocalIdentity,
  userDisplayName,
  withAgentDisplayNames,
} from "@/models/conversations";
import { AgentActivityMsgTypes, CSGCLAW_AGENT_ACTIVITY_TYPE } from "@/shared/constants/messages";
import type { IMConversation, IMMessage } from "@/models/conversations";
import { vi } from "vitest";

const t = (key: string) => key;

it("only resolves a placeholder from a unique local binding, including a direct and channel binding for one agent", () => {
  const users = [
    { id: "user-qa", name: "qa", role: "worker" },
    { id: "user-shared", name: "shared", role: "worker" },
    { id: "user-archived", name: "archived", role: "worker" },
  ];
  const agents = [
    {
      id: "agent-qa",
      user_id: "user-qa",
      name: "QA",
      participants: [{ type: "agent", channel: "csgclaw", user_id: "user-qa" }],
    },
    { id: "agent-a", user_id: "user-shared", name: "Reviewer" },
    { id: "agent-b", user_id: "user-shared", name: "Developer" },
    { id: "agent-archived", user_id: "user-archived", name: "Old", archived_at: "2026-12-01" },
  ];
  const display = buildUsersById(withAgentDisplayNames(users, agents));
  expect(userDisplayName("user-qa", display)).toBe("QA");
  expect(userDisplayName("user-shared", display)).toBe("shared");
  expect(userDisplayName("user-archived", display)).toBe("archived");
});

it("uses bound agent names for placeholder chat handles in Scion events and preserves aliases", () => {
  const users = [
    { id: "user-qa", name: "qa", role: "worker" },
    { id: "user-api", name: "api", role: "worker" },
    { id: "user-alias", name: "Reviewer", role: "worker" },
    { id: "user-unbound", name: "unbound", role: "worker" },
  ];
  const agents = [
    {
      id: "agent-qa",
      name: "测试工程师 2.1",
      participants: [
        { channel: "csgclaw", type: "agent", user_id: "user-qa", name: "测试工程师 2.1" },
        { channel: "csgclaw", type: "agent", user_id: "user-alias", name: "QA" },
      ],
    },
    {
      id: "agent-api",
      name: "后端工程师 1.0",
      participants: [{ channel: "csgclaw", type: "agent", channel_user_ref: "user-api" }],
    },
    { id: "agent-unbound", name: "Unrelated" },
  ];
  const display = buildUsersById(withAgentDisplayNames(users, agents));
  expect(userDisplayName("user-qa", display)).toBe("测试工程师 2.1");
  expect(userDisplayName("user-alias", display)).toBe("Reviewer");
  expect(userDisplayName("user-unbound", display)).toBe("unbound");
  expect(display.get("user-qa")?.name).toBe("qa");
  expect(
    formatEventMessage(
      {
        content: "#55",
        sender_id: "user-qa",
        event: { key: "scion_review_mentioned", actor_id: "user-qa", target_ids: ["user-api"], title: "#55" },
        metadata: { scion_comment_id: "4207" },
      },
      display,
      "zh",
    ),
  ).toBe("测试工程师 2.1 在 Scion 评审 #55 中提及了 后端工程师 1.0");
});

function message(id: string, createdAt: string, senderID = "u-1"): IMMessage {
  return {
    content: `message ${id}`,
    created_at: createdAt,
    id,
    sender_id: senderID,
  };
}

function room(id: string, createdAt: string, extra: Partial<IMConversation> = {}): IMConversation {
  return {
    description: "",
    id,
    is_direct: false,
    members: ["u-1", "u-2"],
    messages: [message(`${id}-message`, createdAt)],
    title: id,
    ...extra,
  };
}

describe("conversation model helpers", () => {
  it("only invites local agents from the agent list by identity", () => {
    const conversation = room("room", "", { members: ["pt-existing"] });
    const worker = { id: "user-worker", name: "Worker", role: "worker" };
    const candidates = roomInviteCandidates(
      conversation,
      [
        worker,
        { id: "user-manager", agent_id: "agent-manager", role: "manager" },
        { id: "user-bound", agent_id: "agent-custom", role: "worker" },
        { id: "user-existing", name: "Existing" },
        { id: "user-archived", agent_state: "archived" },
        { id: "user-relay-history", role: "cloud" },
        { id: "user-old-notifier", legacy_notifier: true },
        { id: "user-notifier-role", role: "notifier" },
        { id: "user-leb4tr", name: "12", role: "worker" },
        { id: "user-stale", name: "Worker", role: "worker" },
        { id: "user-abc-deadbeef", name: "Other agent", role: "worker" },
        { id: "user-mismatch", agent_id: "agent-deleted", role: "worker" },
      ],
      [
        { id: "agent-worker", name: "Worker" },
        { id: "agent-manager", role: "manager" },
        {
          id: "agent-custom",
          participants: [{ id: "pt-custom", channel: "csgclaw", channel_user_ref: "user-bound" }],
        },
        ...["existing", "archived", "relay-history", "old-notifier", "notifier-role", "abc", "mismatch"].map((id) => ({
          id: `agent-${id}`,
        })),
      ],
    );

    expect(candidates.map((user) => user.id)).toEqual([worker.id, "user-manager", "user-bound"]);
  });

  it("shows the actor, assignee and issue status on passive room events", () => {
    const users = new Map([
      ["a", { id: "a", name: "Alice" }],
      ["b", { id: "b", name: "Bob" }],
    ]);
    const event = { key: "scion_issue_changed", actor_id: "a", title: "#12" };
    expect(
      formatEventMessage(
        { content: "", event, metadata: { scion_action: "created", issue_title: "Draft", issue_assignee: "b" } },
        users,
        "en",
      ),
    ).toBe("Alice created #12 Draft and assigned it to Bob");
    expect(formatEventMessage({ content: "", event, metadata: { scion_action: "test" } }, users, "zh")).toBe(
      "Alice 将 #12 更新为「测试」",
    );
  });

  it("formats structured event messages in English and Chinese", () => {
    const usersById = new Map([
      ["u-1", { id: "u-1", name: "Alice" }],
      ["u-2", { id: "u-2", name: "Bob" }],
    ]);

    expect(
      formatEventMessage(
        {
          content: "Alice created the room",
          event: { actor_id: "u-1", key: "room_created", title: "Ops" },
          sender_id: "u-1",
        },
        usersById,
        "en",
      ),
    ).toBe("Alice created the room");

    expect(
      formatEventMessage(
        {
          content: "Alice invited Bob to join the room",
          event: { actor_id: "u-1", key: "room_members_added", target_ids: ["u-2"] },
          mentions: [],
          sender_id: "u-1",
        },
        usersById,
        "zh",
      ),
    ).toBe("Alice 邀请 Bob 加入了房间");
  });

  it.each([
    ["room_created", "Alice 创建了房间", "Alice created the room"],
    ["room_members_added", "Alice 邀请 Worker 加入了房间", "Alice invited Worker to join the room"],
    ["room_members_removed", "Alice 将 Worker 移出了房间", "Alice removed Worker from the room"],
    [
      "agent_archived",
      "Worker 因智能体归档已被移出协作空间",
      "Worker was removed from the collaboration space because the agent was archived",
    ],
    ["agent_restored", "Worker 已恢复并加入协作空间", "Worker was restored and rejoined the collaboration space"],
    [
      "agent_deleted",
      "Worker 因智能体删除已被移出协作空间",
      "Worker was removed from the collaboration space because the agent was deleted",
    ],
  ])("localizes persisted %s events and sidebar previews in the UI language", (key, zh, en) => {
    const usersById = new Map([
      ["user-admin", { id: "user-admin", name: "Alice" }],
      ["user-worker", { id: "user-worker", name: "Worker" }],
    ]);
    const event: IMMessage = {
      kind: "event",
      content: en,
      sender_id: "user-admin",
      event: { key, actor_id: "user-admin", target_ids: ["user-worker"] },
    };
    expect(formatEventMessage(event, usersById, "zh")).toBe(zh);
    expect(formatEventMessage(event, usersById, "en")).toBe(en);
    expect(formatEventMessage(event, usersById, "zh-CN")).toBe(zh);
    expect(formatConversationPreview(event, null, "user-admin", usersById, "zh", t)).toBe(zh);
    expect(event.content).toBe(en);
  });

  it("keeps unknown or incomplete system events readable and uses missing identities as labels", () => {
    const usersById = new Map();
    for (const event of [undefined, { key: "unknown" }, { key: "agent_archived" }, { key: "room_created" }]) {
      expect(formatEventMessage({ content: "Saved notice", event }, usersById, "zh")).toBe("Saved notice");
    }
    expect(
      formatEventMessage(
        { content: "", event: { key: "agent_restored", target_ids: ["user-missing"] } },
        usersById,
        "zh",
      ),
    ).toBe("user-missing 已恢复并加入协作空间");
  });

  it("formats task assignment events from metadata instead of full task instructions", () => {
    const usersById = new Map([["user-dev", { id: "user-dev", name: "dev" }]]);
    const message = {
      content: "Task task-2 assigned to you.\n\nClaim it with: csgclaw-cli task claim --task task-2",
      event: {
        actor_id: "user-manager",
        key: "task_assigned",
        target_ids: ["user-dev"],
        title: "task-2 [查询成都天气]",
      },
      kind: "event",
      sender_id: "user-manager",
    };

    expect(formatEventMessage(message, usersById, "en")).toBe("task-2 [查询成都天气] assigned to dev");
    expect(formatEventMessage(message, usersById, "zh")).toBe("task-2 [查询成都天气] 指派给 dev");
  });

  it("uses message content or conversation subtitle for previews", () => {
    const usersById = new Map();
    expect(
      formatConversationPreview({ content: 'Hello <at user_id="u-1">Alice</at>' }, null, "u-1", usersById, "en", t),
    ).toBe("Hello @Alice");
    expect(formatConversationPreview(null, room("general", "2026-05-15T00:00:00Z"), "u-1", usersById, "en", t)).toBe(
      "",
    );
  });

  it("strips markdown code fences from compact message previews", () => {
    expect(formatMessagePreviewText("```text\nthread title should be plain\n```")).toBe("thread title should be plain");
    expect(formatMessagePreviewText("```text thread title should be plain ```")).toBe("thread title should be plain");
    expect(formatMessagePreviewText("``` thread title should stay plain ```")).toBe("thread title should stay plain");
    expect(formatMessagePreviewText('Hi <at user_id="u-1">Alice</at>')).toBe("Hi @Alice");
    expect(
      formatMessagePreviewText('<slash-command name="use-skill" arg="skill-creator"></slash-command> create README'),
    ).toBe("/skill-creator create README");
    expect(formatMessagePreviewText('<slash-command name="use-skill" arg="skill-creator" />')).toBe("/skill-creator");
    expect(
      formatMessagePreviewText('<slash-command name="use-skill" arg="skill-creator"><b>bad</b></slash-command>'),
    ).toBe('<slash-command name="use-skill" arg="skill-creator"><b>bad</b></slash-command>');
  });

  it("shows the interaction title instead of its JSON envelope in thread previews", () => {
    const content = JSON.stringify({
      type: "com.opencsg.csgclaw.agent.activity",
      version: 1,
      content: {
        msgtype: "com.opencsg.csgclaw.agent.action",
        body: "Permission required",
        action: { id: "permission", kind: "permission", title: "允许执行验证命令？", status: "pending", options: [] },
      },
    });
    expect(formatMessagePreviewText(content)).toBe("允许执行验证命令？");
  });

  it("keeps path-like slash segments in plain text previews", () => {
    expect(splitMessagePreviewText("Open /tmp/build logs")).toEqual([{ text: "Open /tmp/build logs", type: "text" }]);
    expect(splitMessagePreviewText("/skill-creator run tests")).toEqual([
      { text: "/skill-creator", type: "slash" },
      { text: " run tests", type: "text" },
    ]);
  });

  it("formats message timestamps with the browser local timezone", () => {
    const spy = vi.spyOn(Date.prototype, "toLocaleTimeString").mockReturnValue("local time");
    try {
      expect(formatTime("2026-05-26T07:44:00Z", "en")).toBe("local time");
      expect(formatTime("2026-05-26T07:44:00Z", "zh")).toBe("local time");

      expect(spy).toHaveBeenNthCalledWith(1, "en-US", {
        hour: "2-digit",
        minute: "2-digit",
      });
      expect(spy).toHaveBeenNthCalledWith(2, "zh-CN", {
        hour: "2-digit",
        minute: "2-digit",
      });
    } finally {
      spy.mockRestore();
    }
  });

  it("formats layered message timestamps and hover details", () => {
    const enT = (key: string) =>
      key === "timestampToday" ? "Today" : key === "timestampYesterday" ? "Yesterday" : key;
    const zhT = (key: string) => (key === "timestampToday" ? "今天" : key === "timestampYesterday" ? "昨天" : key);
    const now = new Date("2026-06-03T12:00:00+08:00");

    expect(formatMessageTimestampParts("2026-06-03T14:32:45+08:00", "en", enT, now)).toEqual({
      dateTime: "2026-06-03T06:32:45.000Z",
      dividerLabel: "Today",
      label: "14:32",
      shortLabel: "14:32",
      tooltip: "2026-06-03 14:32:45",
    });
    expect(formatMessageTimestampParts("2026-06-02T14:32:45+08:00", "en", enT, now)).toEqual({
      dateTime: "2026-06-02T06:32:45.000Z",
      dividerLabel: "Yesterday",
      label: "Yesterday 14:32",
      shortLabel: "14:32",
      tooltip: "2026-06-02 14:32:45",
    });
    expect(formatMessageTimestampParts("2026-06-01T14:32:45+08:00", "zh", zhT, now)).toEqual({
      dateTime: "2026-06-01T06:32:45.000Z",
      dividerLabel: "周一",
      label: "周一 14:32",
      shortLabel: "14:32",
      tooltip: "2026-06-01 14:32:45",
    });
    expect(formatMessageTimestampParts("2026-05-25T14:32:45+08:00", "zh", zhT, now)).toEqual({
      dateTime: "2026-05-25T06:32:45.000Z",
      dividerLabel: "5月25日",
      label: "5月25日 14:32",
      tooltip: "2026-05-25 14:32:45",
      shortLabel: "14:32",
    });
    expect(formatMessageTimestampParts("2026-05-11T10:25:00+08:00", "en", enT, now)).toEqual({
      dateTime: "2026-05-11T02:25:00.000Z",
      dividerLabel: "05-11",
      label: "05-11 10:25",
      shortLabel: "10:25",
      tooltip: "2026-05-11 10:25:00",
    });
    expect(formatMessageTimestampParts("2025-05-31T13:21:45+08:00", "zh", zhT, now)).toEqual({
      dateTime: "2025-05-31T05:21:45.000Z",
      dividerLabel: "2025年5月31日",
      label: "2025年5月31日 13:21",
      shortLabel: "13:21",
      tooltip: "2025-05-31 13:21:45",
    });
  });

  it("resolves display names and agent/user matches defensively", () => {
    const usersById = new Map([
      ["u-1", { id: "u-1", name: "Alice" }],
      ["u-2", { id: "u-2" }],
    ]);

    expect(userDisplayName("u-1", usersById)).toBe("Alice");
    expect(userDisplayName("u-2", usersById)).toBe("u-2");
    expect(userDisplayName("missing", usersById)).toBe("missing");
    expect(agentMatchesUser({ name: "Worker" }, { id: "u-2", name: "worker" })).toBe(true);
    expect(agentMatchesUser({ name: "Manager" }, { id: "u-3", name: "manager" })).toBe(true);
    expect(
      agentMatchesUser(
        {
          id: "agent-codex-weather",
          name: "codex-weather",
          participants: [
            {
              channel: "csgclaw",
              channel_user_ref: "codex-weather",
              id: "codex-weather",
              user_id: "user-codex-weather",
            },
          ],
        },
        { id: "user-codex-weather", name: "codex-weather" },
      ),
    ).toBe(true);
    expect(agentMatchesUser(null, { id: "u-1" })).toBe(false);
  });

  it("prefers agent identity matches over same-name fallback", () => {
    const notificationParticipant = {
      available: true,
      id: "pt-notification-qa",
      name: "qa",
      participants: [{ id: "pt-notification-qa", user_id: "user-notification-qa" }],
      status: "active",
      type: "notification",
    };
    const offlineWorker = {
      id: "agent-qa",
      name: "qa",
      participants: [{ id: "pt-qa", user_id: "user-qa" }],
      runtime: { state: "runtime_unavailable" },
      user_id: "user-qa",
    };

    expect(resolveAgentForUser([notificationParticipant, offlineWorker], { id: "pt-qa", name: "qa" })).toBe(
      offlineWorker,
    );
  });

  it("keeps deleted identities separate from same-name replacement agents", () => {
    const oldUser = { id: "user-old", name: "worker", agent_state: "deleted" as const, agent_id: "agent-executor" };
    const replacement = { id: "agent-new", name: "worker", user_id: "user-new" };
    expect(agentMatchesUser(replacement, oldUser)).toBe(false);
    expect(resolveAgentForUser([replacement], oldUser)).toBeNull();
    const users = buildUsersById([oldUser, { id: "user-new", name: "worker" }]);
    expect(resolveUserByLocalIdentity("agent-executor", users)).toBe(oldUser);
    expect(resolveUserByLocalIdentity("agent-new", users)?.id).toBe("user-new");
  });

  it("resolves typed participant IDs through canonical local users", () => {
    const usersById = buildUsersById([
      { avatar: "avatar/admin.png", id: "user-admin", name: "admin" },
      { avatar: "avatar/ux.png", id: "user-zaha7h", name: "UX" },
    ]);

    expect(resolveUserByLocalIdentity("pt-zaha7h", usersById)?.avatar).toBe("avatar/ux.png");
    expect(resolveUserByLocalIdentity("pt-agent-zaha7h-d59735ad", usersById)?.name).toBe("UX");
    expect(userDisplayName("pt-zaha7h", usersById)).toBe("UX");
    expect(
      resolveConversationUser(
        {
          description: "",
          id: "room-ux",
          is_direct: true,
          members: ["pt-admin", "pt-zaha7h"],
          messages: [],
          title: "UX",
        },
        "user-admin",
        usersById,
      )?.id,
    ).toBe("user-zaha7h");
  });

  it("detects Feishu-bound human channels from participants", () => {
    const user = {
      id: "admin",
      name: "Admin",
      participants: [
        {
          channel: "feishu",
          channel_user_kind: "open_id",
          channel_user_ref: "ou_admin",
          id: "admin",
          name: "龙韵",
          type: "human",
        },
        {
          agent_id: "u-dev",
          channel: "feishu",
          channel_user_kind: "app_id",
          id: "dev",
          type: "agent",
        },
      ],
    };

    expect(feishuHumanParticipant(user)?.channel_user_ref).toBe("ou_admin");
    expect(humanConnectedChannels(user)).toEqual([
      {
        id: "feishu",
        name: "Feishu",
        participantID: "admin",
        channelUserName: "龙韵",
        channelUserRef: "ou_admin",
      },
    ]);
    expect(hasConnectedHumanChannel(user, "feishu")).toBe(true);
  });

  it("applies IM events without duplicating messages and keeps rooms sorted by latest activity", () => {
    const current = {
      rooms: [room("old", "2026-05-14T00:00:00Z"), room("new", "2026-05-15T00:00:00Z")],
      users: [],
    };

    const next = applyIMEvent(current, {
      message: message("old-new-message", "2026-05-16T00:00:00Z"),
      room_id: "old",
      type: "message.created",
    });

    expect(next.rooms.map((item) => item.id)).toEqual(["old", "new"]);
    expect(next.rooms[0].messages.map((item) => item.id)).toContain("old-new-message");

    const duplicate = applyIMEvent(next, {
      message: {
        ...message("old-new-message", "2026-05-16T00:00:00Z"),
        content: "updated message content",
      },
      room_id: "old",
      type: "message.created",
    });
    expect(duplicate.rooms[0].messages.filter((item) => item.id === "old-new-message")).toHaveLength(1);
    expect(duplicate.rooms[0].messages.find((item) => item.id === "old-new-message")?.content).toBe(
      "updated message content",
    );
  });

  it("registers a cloud message sender before displaying its first reply", () => {
    const cloudSender = { id: "user-relay-new", name: "cloud-agent", role: "cloud", avatar: "C" };
    const next = applyIMEvent(
      { users: [], rooms: [room("cloud-task", "2026-05-14T00:00:00Z")] },
      {
        type: "message.created",
        room_id: "cloud-task",
        sender: cloudSender,
        message: {
          ...message("cloud-reply", "2026-05-16T00:00:00Z"),
          sender_id: cloudSender.id,
          content: "Cloud task failed: incompatible model",
        },
      },
    );
    expect(next.users).toContainEqual(cloudSender);
    expect(next.rooms[0].messages.find((item) => item.id === "cloud-reply")?.content).toContain("incompatible model");
    const retry = applyIMEvent(next, {
      type: "message.created",
      room_id: "cloud-task",
      sender: cloudSender,
      message: next.rooms[0].messages.find((item) => item.id === "cloud-reply"),
    });
    expect(retry.users.filter((item) => item.id === cloudSender.id)).toHaveLength(1);
  });

  it("applies user update events to existing users", () => {
    const current = {
      rooms: [],
      users: [{ avatar: "avatar/3D-1.png", id: "u-alice", name: "alice" }],
    };

    const next = applyIMEvent(current, {
      type: "user.updated",
      user: { avatar: "avatar/cartoon-4.png", id: "u-alice", name: "alice" },
    });

    expect(next.users).toEqual([{ avatar: "avatar/cartoon-4.png", id: "u-alice", name: "alice" }]);
  });

  it("keeps the timeline reference for stale progress but honors explicit moves", () => {
    const progress = (revision: number) => ({
      ...message("progress", "2026-05-15T00:00:00Z"),
      metadata: {
        csgclaw: {
          turn_progress: { id: "turn", revision, status: "running", started_at: "2026-05-15T00:00:00Z", items: [] },
        },
      },
    });
    const latest = progress(2);
    const confirmation = message("confirmation", "2026-05-15T00:01:00Z");
    const current = {
      rooms: [room("general", "", { messages: [latest, confirmation] })],
      users: [],
    };
    expect(appendMessageToData(current, "general", progress(1), "update")).toBe(current);
    expect(appendMessageToData(current, "general", progress(2))).toBe(current);
    const moved = appendMessageToData(current, "general", progress(1), "move");
    expect(moved.rooms[0].messages).toEqual([confirmation, latest]);
    expect(current.rooms[0].messages).toEqual([latest, confirmation]);
  });

  it("keeps thread replies out of the main timeline", () => {
    const current = {
      rooms: [room("general", "2026-05-15T00:00:00Z")],
      users: [],
    };

    const next = appendMessageToData(current, "general", {
      ...message("reply-1", "2026-05-15T00:01:00Z"),
      relates_to: {
        rel_type: THREAD_RELATION_TYPE,
        event_id: "general-message",
      },
    });

    expect(next.rooms[0].messages.map((item) => item.id)).toEqual(["general-message"]);
  });

  it("moves a finalized progress message after confirmation received during the turn", () => {
    const current = {
      rooms: [
        room("general", "2026-05-15T00:00:00Z", {
          messages: [
            message("turn-final", "2026-05-15T00:00:00Z", "agent"),
            message("confirmation", "2026-05-15T00:01:00Z", "user"),
          ],
        }),
      ],
      users: [],
    };

    const next = appendMessageToData(current, "general", {
      ...message("turn-final", "2026-05-15T00:02:00Z", "agent"),
      content: "已提交生成任务。",
    });

    expect(next.rooms[0].messages.map((item) => item.id)).toEqual(["confirmation", "turn-final"]);
    expect(next.rooms[0].messages[1].content).toBe("已提交生成任务。");
  });

  it("moves a finalized thread reply after confirmation and updates the thread summary", () => {
    const root = message("root", "2026-05-15T00:00:00Z");
    const relatesTo = { rel_type: THREAD_RELATION_TYPE, event_id: root.id };
    const progress = { ...message("turn-final", "2026-05-15T00:01:00Z", "agent"), relates_to: relatesTo };
    const confirmation = { ...message("confirmation", "2026-05-15T00:02:00Z", "user"), relates_to: relatesTo };
    const final = { ...progress, created_at: "2026-05-15T00:03:00Z", content: "已提交生成任务。" };
    const thread = {
      room_id: "direct",
      root,
      replies: [progress, confirmation],
      summary: { root_id: root.id, reply_count: 2, latest_reply: confirmation },
    };

    const next = appendReplyToThreadView(thread, final);

    expect(next?.replies).toEqual([confirmation, final]);
    expect(next?.summary).toEqual({ root_id: root.id, reply_count: 2, latest_reply: final });
    expect(next?.root?.thread).toEqual(next?.summary);
  });

  it("applies room messages cleared events as authoritative room updates", () => {
    const current = {
      rooms: [
        room("general", "2026-05-15T00:00:00Z", {
          messages: [message("old-root", "2026-05-15T00:00:00Z")],
          threads: [{ root_message_id: "old-root" }],
        }),
        room("other", "2026-05-15T00:02:00Z", {
          messages: [message("other-message", "2026-05-15T00:02:00Z")],
        }),
      ],
      users: [],
    };

    const next = applyIMEvent(current, {
      room: { ...current.rooms[0], messages: [], threads: [] },
      room_id: "general",
      type: "room.messages_cleared",
    });

    expect(next.rooms.find((item) => item.id === "general")?.messages).toEqual([]);
    expect(next.rooms.find((item) => item.id === "general")?.threads).toEqual([]);
    expect(next.rooms.find((item) => item.id === "other")?.messages.map((item) => item.id)).toEqual(["other-message"]);
  });

  it("removes a deleted attachment from messages and retained thread context without removing messages", () => {
    const attachment = {
      id: "file-1",
      name: "movie.mkv",
      kind: "file",
      media_type: "video/matroska",
      size_bytes: 12,
      sha256: "hash",
      created_at: "now",
      download_url: "/file",
    };
    const source = { ...message("source", "2026-05-15T00:00:00Z"), attachments: [attachment] };
    const current = {
      rooms: [
        room("general", "2026-05-15T00:00:00Z", {
          messages: [source],
          threads: [{ root_message_id: "source", context: [source] }],
        }),
        room("other", "2026-05-15T00:00:00Z", { messages: [source] }),
      ],
      users: [],
    };
    const next = applyIMEvent(current, {
      type: "room.attachment_deleted",
      room_id: "general",
      attachment_id: "file-1",
    });
    expect(next.rooms[0].messages[0].attachments).toEqual([]);
    expect(next.rooms[0].threads?.[0].context?.[0].attachments).toEqual([]);
    expect(next.rooms[0].messages[0].content).toBe(source.content);
    expect(next.rooms[1].messages[0].attachments).toEqual([attachment]);
    expect(current.rooms[0].messages[0].attachments).toEqual([attachment]);
    const thread = removeAttachmentFromThreadView(
      { root: source, context: [source], replies: [source], summary: { latest_reply: source } },
      "file-1",
    );
    expect(
      [thread?.root, ...(thread?.context ?? []), ...(thread?.replies ?? []), thread?.summary?.latest_reply].every(
        (item) => item?.attachments?.length === 0,
      ),
    ).toBe(true);
  });

  it("preserves newer messages when applying an older room notification event", () => {
    const staleRoom = room("general", "2026-05-15T00:00:00Z", { notify_all_agents: false });
    const current = appendMessageToData(
      {
        rooms: [staleRoom],
        users: [],
      },
      "general",
      message("new-message", "2026-05-15T00:01:00Z"),
    );

    const next = applyIMEvent(current, {
      room: { ...staleRoom, notify_all_agents: true },
      room_id: "general",
      type: "room.updated",
    });

    expect(next.rooms[0].notify_all_agents).toBe(true);
    expect(next.rooms[0].messages.map((item) => item.id)).toEqual(["general-message", "new-message"]);
  });

  it("preserves newer messages when merging an older room notification response", () => {
    const staleRoom = room("general", "2026-05-15T00:00:00Z", { notify_all_agents: false });
    const current = appendMessageToData(
      {
        rooms: [staleRoom],
        users: [],
      },
      "general",
      message("new-message", "2026-05-15T00:01:00Z"),
    );

    const next = mergeRoomMetadataUpdateInData(current, {
      ...staleRoom,
      notify_all_agents: true,
    });

    expect(next.rooms[0].notify_all_agents).toBe(true);
    expect(next.rooms[0].messages.map((item) => item.id)).toEqual(["general-message", "new-message"]);
  });

  it("syncs room metadata across clients without replacing loaded history", () => {
    const messages = [message("latest", "2026-05-15T00:01:00Z")];
    const threads = [{ root_message_id: "latest", context: messages }];
    const original = room("task", "2026-05-15T00:00:00Z", {
      messages,
      threads,
      configuration: { model_id: "old-model", reasoning_effort: "low" },
    });
    const other = room("other", "2026-05-15T00:00:00Z");
    const current = { rooms: [original, other], users: [] };
    const updated = {
      ...original,
      title: "Renamed",
      custom_title: true,
      pinned: true,
      archived: true,
      configuration: { model_id: "new-model", reasoning_effort: "high" },
      messages: [],
      threads: [],
    };
    const next = applyIMEvent(current, { type: "room.updated", room: updated });
    expect(next.rooms[0]).toMatchObject({
      title: "Renamed",
      custom_title: true,
      pinned: true,
      archived: true,
      configuration: updated.configuration,
    });
    expect(next.rooms[0].messages).toBe(messages);
    expect(next.rooms[0].threads).toBe(threads);
    expect(next.rooms[1]).toBe(other);
    expect(original.configuration?.model_id).toBe("old-model");
    // False metadata flags are omitted in the server's full room snapshot.
    const { pinned: _pinned, archived: _archived, ...restored } = updated;
    const final = applyIMEvent(next, { type: "room.updated", room: restored });
    expect(final.rooms[0].pinned).toBe(false);
    expect(final.rooms[0].archived).toBe(false);
    expect(final.rooms[0].configuration?.model_id).toBe("new-model");
    expect(final.rooms[0].messages).toBe(messages);
  });

  it("adds an unknown room received through a room notification event", () => {
    const current = {
      rooms: [],
      users: [],
    };

    const next = applyIMEvent(current, {
      room: room("general", "2026-05-15T00:00:00Z", { notify_all_agents: true }),
      room_id: "general",
      type: "room.updated",
    });

    expect(next.rooms[0].notify_all_agents).toBe(true);
  });

  it("applies room members removed events as authoritative room updates", () => {
    const current = {
      rooms: [
        room("general", "2026-05-15T00:00:00Z", {
          members: ["u-1", "u-2", "u-3"],
        }),
      ],
      users: [],
    };

    const next = applyIMEvent(current, {
      room: { ...current.rooms[0], members: ["u-1", "u-3"] },
      room_id: "general",
      type: "room.members_removed",
    });

    expect(next.rooms.find((item) => item.id === "general")?.members).toEqual(["u-1", "u-3"]);
  });

  it("removes deleted rooms from bootstrap data", () => {
    const current = {
      rooms: [room("general", "2026-05-15T00:00:00Z"), room("other", "2026-05-15T00:02:00Z")],
      users: [],
    };

    const next = applyIMEvent(current, {
      room_id: "general",
      type: "room.deleted",
    });

    expect(next.rooms.map((item) => item.id)).toEqual(["other"]);
  });

  it("applies thread event summaries to root messages and exposes thread views", () => {
    const root = message("root-1", "2026-05-15T00:00:00Z");
    const current = {
      rooms: [
        room("general", "2026-05-15T00:00:00Z", {
          messages: [root],
        }),
      ],
      users: [],
    };

    const next = applyIMEvent(current, {
      room_id: "general",
      thread: {
        room_id: "general",
        root,
        replies: [message("reply-1", "2026-05-15T00:01:00Z")],
        summary: {
          context_summary: { root_excerpt: "Root excerpt", message_count: 1 },
          reply_count: 1,
          root_id: "root-1",
        },
      },
      type: "thread.updated",
    });

    expect(next.rooms[0].messages[0].thread?.reply_count).toBe(1);
    expect(next.rooms[0].threads?.[0].root_message_id).toBe("root-1");
    const views = conversationThreadViews(next.rooms[0]);
    expect(views).toHaveLength(1);
    expect(views[0].summary?.context_summary?.root_excerpt).toBe("Root excerpt");
  });

  it("does not expose threads until they have a reply", () => {
    const root = {
      ...message("root-1", "2026-05-15T00:00:00Z"),
      thread: {
        reply_count: 0,
        root_id: "root-1",
      },
    };

    expect(
      conversationThreadViews(
        room("general", "2026-05-15T00:00:00Z", {
          messages: [root],
        }),
      ),
    ).toEqual([]);
  });

  it("removes deleted users from users, room members, and their messages", () => {
    const current = {
      rooms: [
        room("kept", "2026-05-15T00:00:00Z", {
          members: ["u-1", "u-2", "u-3"],
          messages: [
            message("from-1", "2026-05-15T00:00:00Z", "u-1"),
            message("from-2", "2026-05-15T00:01:00Z", "u-2"),
          ],
        }),
        room("removed", "2026-05-15T00:00:00Z", {
          members: ["u-1", "u-2"],
          messages: [message("from-2-only", "2026-05-15T00:00:00Z", "u-2")],
        }),
      ],
      users: [
        { id: "u-1", name: "Alice" },
        { id: "u-2", name: "Bob" },
      ],
    };

    const next = removeUserFromData(current, "u-2");

    expect(next.users).toEqual([{ id: "u-1", name: "Alice" }]);
    expect(next.rooms.map((item) => item.id)).toEqual(["kept"]);
    expect(next.rooms[0].members).toEqual(["u-1", "u-3"]);
    expect(next.rooms[0].messages.map((item) => item.id)).toEqual(["from-1"]);
  });

  it("classifies agent roster events and latest timestamps", () => {
    expect(isAgentRosterEvent({ type: "user.created" })).toBe(true);
    expect(isAgentRosterEvent({ type: "user.updated" })).toBe(true);
    expect(isAgentRosterEvent({ type: "participant.created", participant: { id: "pt-worker" } })).toBe(true);
    expect(isAgentRosterEvent({ room: { is_direct: true }, type: "room.created" })).toBe(true);
    expect(isAgentRosterEvent({ room: { is_direct: false }, type: "room.created" })).toBe(false);
    expect(latestAt({ messages: [] })).toBe(0);
    expect(
      sortConversations([room("old", "2026-05-14T00:00:00Z"), room("new", "2026-05-15T00:00:00Z")]).map(
        (item) => item.id,
      ),
    ).toEqual(["new", "old"]);
  });

  it("classifies non-message agent activity messages", () => {
    expect(isToolCallMessage("🔧 Running tool")).toBe(true);
    expect(isToolCallMessage('🔎 Web Search: for "上海天气" (top 5) {"query":"上海天气"}')).toBe(true);
    expect(isToolCallMessage("📖 Read: from ~/.codex/workspace/skills/gitlab/SKILL.md")).toBe(true);
    expect(isToolCallMessage("🧠 Memory Search: GitLab issues user context")).toBe(true);
    expect(isToolCallMessage("🛠️ run cd → run python3 scripts/ensure_gitlab_auth.py")).toBe(true);
    expect(isToolCallMessage('📩 Message\n{"channel":"csgclaw","result":{"ok":true}}')).toBe(true);
    expect(
      isToolCallMessage({
        content: JSON.stringify({
          type: CSGCLAW_AGENT_ACTIVITY_TYPE,
          content: {
            msgtype: AgentActivityMsgTypes.tool,
            body: "Running tool",
            tool: { id: "tool-1", status: "running", title: "Run shell command" },
          },
        }),
      }),
    ).toBe(true);
    expect(
      isToolCallMessage({
        content: JSON.stringify({
          type: CSGCLAW_AGENT_ACTIVITY_TYPE,
          content: {
            msgtype: AgentActivityMsgTypes.action,
            body: "Codex wants permission",
            action: { id: "perm-1", status: "pending", title: "Run shell command" },
          },
        }),
      }),
    ).toBe(false);
    expect(
      isToolCallMessage({
        content: "Inspect workspace state",
        metadata: { codex: { delivery_kind: "tool", request_id: "msg-user" } },
      }),
    ).toBe(true);
    expect(
      isToolCallMessage({
        content: "Done.",
        metadata: { codex: { delivery_kind: "final", request_id: "msg-user" } },
      }),
    ).toBe(false);
    expect(
      isToolCallMessage({
        content: "Inspect workspace state",
        metadata: { codex: { delivery_kind: "tool", request_id: "msg-user" } },
      }),
    ).toBe(true);
  });
});

it("renders historical task feedback without raw mentions, full results or control instructions", () => {
  const output = formatEventMessage(
    {
      id: "feedback",
      sender_id: "dev",
      metadata: { task_id: "task-12" },
      content: '<at user_id="manager">manager</at> result details\nYou coordinate this whole Room. Read room-task list',
      event: { key: "task_feedback", title: "task-12: pending_review. Long detailed result" },
    },
    new Map(),
    "zh",
  );
  expect(output).toContain("task-12");
  expect(output).toContain("交由管理智能体处理");
  expect(output).not.toMatch(/<at|room-task|coordinate|Long detailed/);
});
