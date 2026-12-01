import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { IntroductionMarkdown } from "./IntroductionCard";

const toggleLabels = { expand: "Read more", collapse: "Show less" };

afterEach(() => vi.restoreAllMocks());

it("keeps short Markdown and editor previews fully readable", () => {
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(132);
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(60);
  const { rerender } = render(
    <IntroductionMarkdown text="[Reference](https://example.com)" toggleLabels={toggleLabels} />,
  );
  expect(screen.getByRole("link", { name: "Reference" })).toBeVisible();
  expect(screen.queryByRole("button")).toBeNull();

  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(240);
  rerender(<IntroductionMarkdown text="[Draft reference](https://example.com)" />);
  expect(screen.getByRole("link", { name: "Draft reference" })).toBeVisible();
  expect(screen.queryByRole("button")).toBeNull();
});

it("expands a long introduction and keeps clipped links out of the tab order", async () => {
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(132);
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(240);
  const user = userEvent.setup();
  render(
    <IntroductionMarkdown
      text={"A brief introduction.\n\n[Additional details](https://example.com)"}
      toggleLabels={toggleLabels}
    />,
  );
  const toggle = screen.getByRole("button", { name: "Read more" });
  expect(screen.getByText("A brief introduction.", { selector: "span" })).toBeInTheDocument();
  expect(screen.queryByRole("link")).toBeNull();
  expect(toggle).toHaveAttribute("aria-expanded", "false");

  await user.click(toggle);
  expect(screen.getByRole("link", { name: "Additional details" })).toBeVisible();
  expect(toggle).toHaveAccessibleName("Show less");
  expect(toggle).toHaveAttribute("aria-expanded", "true");

  await user.click(toggle);
  expect(screen.queryByRole("link")).toBeNull();
  expect(toggle).toHaveFocus();
  expect(toggle).toHaveAttribute("aria-expanded", "false");
});
