import { describe, expect, it } from "vitest";
import { connectorLogoSource } from "@/shared/connectorLogo";

describe("connectorLogoSource", () => {
  it.each([
    ["Scion", "icons/csgscion.svg"],
    ["CSGScion", "icons/csgscion.svg"],
    ["scion-connector", "icons/csgscion.svg"],
    ["可灵 AI", "icons/kling.png"],
    ["Kling AI", "icons/kling.png"],
    ["Kling", "icons/kling.png"],
    ["kling-connector", "icons/kling.png"],
    ["飞书", "icons/feishu.png"],
    ["Feishu", "icons/feishu.png"],
    ["钉钉", "icons/dingtalk.png"],
    ["DingTalk", "icons/dingtalk.png"],
    ["企业微信", "icons/wecom.png"],
    ["WeCom", "icons/wecom.png"],
    ["腾讯会议", "icons/tencent-meeting.png"],
    ["Tencent Meeting", "icons/tencent-meeting.png"],
    ["tencent-meeting", "icons/tencent-meeting.png"],
    ["GitHub", "icons/github.svg"],
    ["GitLab", "icons/gitlab.svg"],
  ])("maps %s to its connector logo", (name, src) => {
    expect(connectorLogoSource(name)).toBe(src);
  });

  it.each(["", "LLM Wiki", "自定义连接器"])("returns undefined for %s", (name) => {
    expect(connectorLogoSource(name)).toBeUndefined();
  });

  it("does not match unrelated names", () => {
    expect(connectorLogoSource("klingon-tools")).toBeUndefined();
    expect(connectorLogoSource("scionlike")).toBeUndefined();
  });

  it("prefers a recognized identity and falls back to the display name", () => {
    expect(connectorLogoSource("scion", "自定义名称")).toBe("icons/csgscion.svg");
    expect(connectorLogoSource("unknown-id", "CSGScion")).toBe("icons/csgscion.svg");
    expect(connectorLogoSource("github", "Scion integration")).toBe("icons/github.svg");
  });
});
