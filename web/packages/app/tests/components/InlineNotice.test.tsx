import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ComposerDraftSaveNotice } from "@/components/business/ComposerDraftSaveNotice";
import { Field, InlineNotice, TextInput } from "@/components/ui";
import { createTranslator } from "@/shared/i18n";

describe("InlineNotice", () => {
  it.each(["info", "success", "warning", "error"] as const)(
    "announces %s once and stays visible by default",
    (tone) => {
      render(<InlineNotice tone={tone}>Message</InlineNotice>);
      const message = screen.getByRole(tone === "error" || tone === "warning" ? "alert" : "status");
      expect(message).toHaveTextContent("Message");
      expect(message.closest("[aria-live]")).toBeNull();
      expect(screen.queryByRole("button")).toBeNull();
    },
  );

  it("dismisses only the current attempt and leaves field validation and input intact", async () => {
    const user = userEvent.setup();
    const dismiss = vi.fn();
    const form = (attempt: string) => (
      <>
        <Field label="Name" error="Too short">
          <TextInput defaultValue="A" />
        </Field>
        <InlineNotice tone="error" messageKey={attempt} closeLabel="Dismiss" onDismiss={dismiss}>
          Save failed
        </InlineNotice>
      </>
    );
    const { rerender } = render(form("1"));
    const input = screen.getByRole("textbox");
    await user.type(input, "B");
    await user.tab();
    expect(screen.getByRole("button", { name: "Dismiss" })).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(dismiss).toHaveBeenCalledTimes(1);
    rerender(form("1"));
    expect(screen.queryByText("Save failed")).toBeNull();
    expect(input).toHaveValue("AB");
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveAccessibleDescription("Too short");
    rerender(form("2"));
    expect(screen.getByText("Save failed")).toBeVisible();
  });

  it("keeps retry separate from dismissal and shows the next draft failure", async () => {
    const user = userEvent.setup();
    const t = createTranslator("zh");
    const onRetry = vi.fn();
    const onDismiss = vi.fn();
    const notice = <ComposerDraftSaveNotice t={t} onRetry={onRetry} onDismiss={onDismiss} />;
    const { rerender } = render(notice);
    await user.click(screen.getByRole("button", { name: t("composerDraftRetrySave") }));
    expect(onRetry).toHaveBeenCalledTimes(1);
    expect(onDismiss).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: t("close") }));
    expect(onDismiss).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("alert")).toBeNull();
    rerender(<ComposerDraftSaveNotice t={t} />);
    rerender(notice);
    expect(screen.getByRole("alert")).toHaveTextContent(t("composerDraftSaveFailed"));
  });
});
