import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { AppIcon } from "./AgentAppsPanel";

describe("AppIcon", () => {
  it.each([
    ["kling", "icons/kling.png"],
    ["wecom", "icons/wecom.png"],
    ["dingtalk", "icons/dingtalk.png"],
    ["tencent-meeting", "icons/tencent-meeting.png"],
  ])("renders the official brand icon for %s", (appID, src) => {
    const { container } = render(<AppIcon appID={appID} />);
    const img = container.querySelector("img");

    expect(img).toBeInTheDocument();
    expect(img).toHaveAttribute("src", src);
    expect(img).toHaveAttribute("width", "28");
    expect(img).toHaveAttribute("height", "28");
    expect(img).toHaveAttribute("alt", "");
    expect(container.querySelector("svg")).not.toBeInTheDocument();
  });
});
