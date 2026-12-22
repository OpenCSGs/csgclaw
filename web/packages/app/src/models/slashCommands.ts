export type SlashCommandPayload = {
  arg: string;
  body: string;
  name: string;
};

export type SlashPickerCandidateType = "command" | "skill";

export type SlashSkillOption = {
  id?: string;
  enabled?: boolean;
  description?: string;
  error?: string;
  name: string;
  source?: string;
  version?: string;
};

export type SlashPickerCandidate = {
  description?: string;
  disabled?: boolean;
  name: string;
  type: SlashPickerCandidateType;
};

const suggestedActionCommands: readonly SlashPickerCandidate[] = [
  {
    description: "建议创建智能体，不会自动执行",
    name: "创建智能体",
    type: "command",
  },
  {
    description: "建议创建智能体团队，不会自动执行",
    name: "创建智能体团队",
    type: "command",
  },
  {
    description: "建议创建房间，不会自动执行",
    name: "创建房间",
    type: "command",
  },
];

const slashCommandNamePattern = /^[A-Za-z][A-Za-z0-9_-]{0,63}$/;
const slashCommandOpenPattern = /^<slash-command(?:\s|>|\/)/;
const slashCommandCloseTag = "</slash-command>";

export function parseSlashCommand(content: unknown): SlashCommandPayload | null {
  const cleaned = String(content ?? "").trim();
  if (!slashCommandOpenPattern.test(cleaned) || typeof DOMParser === "undefined") {
    return null;
  }

  const elementEnd = findSlashCommandElementEnd(cleaned);
  if (elementEnd === null) {
    return null;
  }

  const elementSource = cleaned.slice(0, elementEnd);
  const prompt = cleaned.slice(elementEnd).trim();
  const doc = new DOMParser().parseFromString(elementSource, "application/xml");
  if (doc.querySelector("parsererror")) {
    return null;
  }

  const root = doc.documentElement;
  if (!root || root.localName !== "slash-command" || root.namespaceURI) {
    return null;
  }

  const allowedAttributes = new Set(["name", "arg"]);
  const seenAttributes = new Set<string>();
  for (const attr of Array.from(root.attributes)) {
    if (seenAttributes.has(attr.name)) {
      return null;
    }
    seenAttributes.add(attr.name);
    if (attr.namespaceURI || !allowedAttributes.has(attr.name)) {
      return null;
    }
  }

  const name = (root.getAttribute("name") ?? "").trim();
  const arg = (root.getAttribute("arg") ?? "").trim();
  if (!slashCommandNamePattern.test(name) || /[\r\n\t]/.test(arg) || arg.length > 256) {
    return null;
  }

  for (const child of Array.from(root.childNodes)) {
    if (child.nodeType !== Node.TEXT_NODE && child.nodeType !== Node.CDATA_SECTION_NODE) {
      return null;
    }
  }
  if ((root.textContent ?? "").trim() !== "") {
    return null;
  }

  return {
    arg,
    body: prompt,
    name,
  };
}

export function renderSlashCommandAsText(content: unknown): string | null {
  const command = parseSlashCommand(content);
  if (!command) {
    return null;
  }

  if (command.name === "use-skill") {
    return command.body ? `/${command.arg} ${command.body}` : `/${command.arg}`;
  }
  if (command.name === "new" && (command.arg === "" || command.arg === "conversation")) {
    return command.body ? `/new ${command.body}` : "/new";
  }
  return null;
}

export function renderSlashCommandPreviewText(content: unknown): string {
  const slashCommandText = renderSlashCommandAsText(content);
  if (slashCommandText !== null) {
    return slashCommandText;
  }
  return String(content ?? "");
}

export function slashCommandLabel(name: string, t: (key: string) => string): string {
  if (name === "创建智能体") return t("slashCreateAgent");
  if (name === "创建智能体团队") return t("slashCreateAgentTeam");
  if (name === "创建房间") return t("slashCreateRoom");
  return name;
}

export function slashCommandDisplayDescription(
  name: string,
  description: string | undefined,
  t: (key: string) => string,
) {
  if (name === "创建智能体") return t("slashCreateAgentDescription");
  if (name === "创建智能体团队") return t("slashCreateAgentTeamDescription");
  if (name === "创建房间") return t("slashCreateRoomDescription");
  return description;
}

export function matchComposerCommand(text: string) {
  /* 长的放前面：`/创建智能体团队` 必须整体命中，不能只吃成 `/创建智能体` */
  return /^(\s*)(\/(?:创建智能体团队|创建智能体|创建房间|Create Agent Team|Create Agent|Create Room|new))(?=\s|$)/u.exec(
    text,
  );
}

export function canonicalizeComposerCommand(text: string): string {
  const match = matchComposerCommand(text);
  const alias = match?.[2];
  if (!match || !alias || !/^\/Create /.test(alias)) return text;
  const command =
    alias === "/Create Agent Team" ? "/创建智能体团队" : alias === "/Create Agent" ? "/创建智能体" : "/创建房间";
  return match[1] + command + text.slice(match[0].length);
}

export function composerActionSuggestions(content: string, canManage = true): SlashPickerCandidate[] {
  const normalized = String(content || "").trim();
  if (!normalized || normalized.startsWith("/")) {
    return [];
  }
  const result: SlashPickerCandidate[] = [];
  /* 团队要在智能体前面判：`创建智能体团队` 也匹配「创建…智能体」那条 */
  if (/(创建|新建|组建).{0,12}(智能体)?团队|\b(create|build)\s+(?:(?:a|an|new)\s+)*agent\s+team\b/iu.test(normalized)) {
    result.push(suggestedActionCommands[1]);
  } else if (/(创建|新建).{0,12}(智能体|agent)|\b(create|build)\s+(?:(?:a|an|new)\s+)*agent\b/iu.test(normalized)) {
    result.push(suggestedActionCommands[0]);
  }
  if (/(创建|新建).{0,12}(房间|room)|\bcreate\s+(?:(?:a|new)\s+)*room\b/iu.test(normalized)) {
    result.push(suggestedActionCommands[2]);
  }
  return canManage ? result : result.map((command) => ({ ...command, disabled: true }));
}

export function isManagementSlashCommand(text: string): boolean {
  const match = matchComposerCommand(text);
  return Boolean(match && match[2] !== "/new");
}

export function isNewConversationSlashCommand(content: unknown): boolean {
  const command = parseSlashCommand(content);
  return Boolean(command?.name === "new" && (command.arg === "" || command.arg === "conversation"));
}

function findSlashCommandElementEnd(content: string): number | null {
  const openEnd = findTagEndOutsideQuotes(content, 0);
  if (openEnd === null) {
    return null;
  }

  const openTag = content.slice(0, openEnd + 1);
  if (/\/\s*>$/.test(openTag)) {
    return openEnd + 1;
  }

  const closeStart = content.indexOf(slashCommandCloseTag, openEnd + 1);
  if (closeStart < 0) {
    return null;
  }

  const elementBody = content.slice(openEnd + 1, closeStart);
  if (elementBody.trim() !== "") {
    return null;
  }
  return closeStart + slashCommandCloseTag.length;
}

function findTagEndOutsideQuotes(content: string, start: number): number | null {
  let quote: '"' | "'" | null = null;
  for (let idx = start; idx < content.length; idx += 1) {
    const char = content[idx];
    if (quote) {
      if (char === quote) {
        quote = null;
      }
      continue;
    }
    if (char === '"' || char === "'") {
      quote = char;
      continue;
    }
    if (char === ">") {
      return idx;
    }
  }
  return null;
}

export type SkillContinuation = {
  scope?: string;
  hasMore: boolean;
  loading: boolean;
  failed: boolean;
  loadMore: () => Promise<boolean>;
  retry: () => void;
};

export const builtinSlashCommandNames = ["new"];
export const suggestedSlashCommandNames = suggestedActionCommands.map((command) => command.name);

export function slashSkillCommandText(skillName: string): string {
  return slashSkillCommandTextWithBody(skillName, "");
}

function slashSkillCommandTextWithBody(skillName: string, body = ""): string {
  const skillArg = escapeXMLAttribute(String(skillName || "").trim());
  const base = `<slash-command name="use-skill" arg="${skillArg}"></slash-command>`;
  const normalizedBody = String(body ?? "").trim();
  if (!normalizedBody) {
    return base;
  }
  return `${base} ${normalizedBody}`;
}

/**
 * True when this composer text would be sent as a slash command.
 *
 * The parsers read the command from the first character, so anything prepended
 * to the text (such as quoted excerpts) silently demotes it to prose; callers
 * use this to refuse that combination instead of dropping the command.
 */
export function startsWithSlashCommand(text: string): boolean {
  return Boolean(parseSlashCommand(text) ?? parseSlashShorthandToPayload(text) ?? matchComposerCommand(text));
}

export function normalizeSlashShorthandForPayload(text: string, matchedSkillID = ""): string {
  text = canonicalizeComposerCommand(text);
  const shorthand = parseSlashShorthandToPayload(text, matchedSkillID);
  if (!shorthand) {
    return text;
  }
  if (shorthand.name === "new") {
    return slashNewConversationCommandTextWithBody(shorthand.body);
  }
  return slashSkillCommandTextWithBody(shorthand.arg, shorthand.body);
}

function slashNewConversationCommandTextWithBody(body = ""): string {
  const base = '<slash-command name="new" arg="conversation"></slash-command>';
  const normalizedBody = String(body ?? "").trim();
  if (!normalizedBody) {
    return base;
  }
  return `${base} ${normalizedBody}`;
}

export function slashShorthandCandidate(text: string): { arg: string; body: string; name: "new" | "use-skill" } | null {
  const trimmed = text.trimStart();
  if (!trimmed.startsWith("/") || trimmed.startsWith("//")) {
    return null;
  }

  const afterSlash = trimmed.slice(1).replace(/^\s+/, "");
  if (!afterSlash) {
    return null;
  }
  let arg = afterSlash;
  let body = "";
  for (let index = 0; index < afterSlash.length; index++) {
    if (/\s/u.test(afterSlash[index])) {
      arg = afterSlash.slice(0, index);
      body = afterSlash.slice(index);
      break;
    }
  }
  if (!arg) {
    return null;
  }
  if (arg.toLowerCase() === "new") {
    return {
      arg: "conversation",
      body: body.trim(),
      name: "new",
    };
  }
  if (arg.length > 256 || !isValidSkillSlug(arg)) {
    return null;
  }
  return {
    arg,
    body: body.trim(),
    name: "use-skill",
  };
}

export function parseSlashShorthandToPayload(text: string, matchedSkillID = "") {
  const candidate = slashShorthandCandidate(text);
  return candidate?.name === "use-skill" && candidate.arg !== matchedSkillID ? null : candidate;
}

function isValidSkillSlug(value: string): boolean {
  return value.split("/").every((part) => part !== "." && part !== ".." && /^[A-Za-z0-9._-]+$/u.test(part));
}

function escapeXMLAttribute(value: string): string {
  return value.replaceAll("&", "&amp;").replaceAll('"', "&quot;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");
}
