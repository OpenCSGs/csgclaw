type ConnectorBrand = "feishu" | "github" | "gitlab" | "kling" | "dingtalk" | "wecom" | "tencent-meeting" | "scion";

function connectorBrand(value: string): ConnectorBrand | undefined {
  const name = value.trim().toLowerCase();
  if (/(?:^|[^a-z0-9])(?:csgscion|scion)(?:$|[^a-z0-9])/u.test(name)) return "scion";
  if (name.startsWith("飞书") || /(?:^|[^a-z0-9])(?:feishu|lark)(?:$|[^a-z0-9])/u.test(name)) return "feishu";
  if (name.startsWith("钉钉") || /(?:^|[^a-z0-9])dingtalk(?:$|[^a-z0-9])/u.test(name)) return "dingtalk";
  if (name.startsWith("企业微信") || /(?:^|[^a-z0-9])wecom(?:$|[^a-z0-9])/u.test(name)) return "wecom";
  if (name.startsWith("腾讯会议") || /(?:^|[^a-z0-9])tencent[- ]?meeting(?:$|[^a-z0-9])/u.test(name))
    return "tencent-meeting";
  if (/(?:^|[^a-z0-9])github(?:$|[^a-z0-9])/u.test(name)) return "github";
  if (/(?:^|[^a-z0-9])gitlab(?:$|[^a-z0-9])/u.test(name)) return "gitlab";
  if (name.includes("可灵") || /(?:^|[^a-z0-9])(?:kling|klingai)(?:$|[^a-z0-9])/u.test(name)) return "kling";
  return undefined;
}

export function connectorLogoSource(...names: (string | undefined)[]): string | undefined {
  const brand = names.map((name) => connectorBrand(name ?? "")).find(Boolean);
  if (brand === "scion") return "icons/csgscion.svg";
  if (brand === "feishu") return "icons/feishu.png";
  if (brand === "github") return "icons/github.svg";
  if (brand === "gitlab") return "icons/gitlab.svg";
  if (brand === "kling") return "icons/kling.png";
  if (brand === "dingtalk") return "icons/dingtalk.png";
  if (brand === "wecom") return "icons/wecom.png";
  if (brand === "tencent-meeting") return "icons/tencent-meeting.png";
  return undefined;
}
