import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { RoomCollaborationGuide } from "./RoomCollaborationGuide";

it("saves the guide inline and shows the saved value", async () => {
  const user = userEvent.setup();
  const save = vi.fn();
  function Harness() {
    const [guide, setGuide] = useState("Initial guide");
    return (
      <RoomCollaborationGuide
        guide={guide}
        t={(key) => key}
        onSave={async (value) => {
          save(value);
          setGuide(value);
        }}
      />
    );
  }
  render(<Harness />);
  const editor = screen.getByRole("textbox", { name: "teamGuideTab" });
  expect(editor).toHaveValue("Initial guide");
  await user.clear(editor);
  await user.type(editor, "Ask before publishing.");
  await user.click(screen.getByRole("button", { name: "save" }));
  expect(save).toHaveBeenCalledWith("Ask before publishing.");
  expect(editor).toHaveValue("Ask before publishing.");
  expect(screen.getByRole("status")).toHaveTextContent("roomGuideSaved");
});

it("retains the edited guide for a retry after a failed save", async () => {
  const user = userEvent.setup();
  const save = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(undefined);
  render(<RoomCollaborationGuide guide="" t={(key) => key} onSave={save} />);
  const editor = screen.getByRole("textbox", { name: "teamGuideTab" });
  const submit = screen.getByRole("button", { name: "save" });
  await user.type(editor, "Retry this.");
  await user.click(submit);
  expect(await screen.findByText("roomGuideSaveFailed")).toBeVisible();
  expect(editor).toHaveValue("Retry this.");
  await user.click(submit);
  expect(save).toHaveBeenNthCalledWith(2, "Retry this.");
  expect(await screen.findByText("roomGuideSaved")).toBeVisible();
  expect(screen.queryByText("roomGuideSaveFailed")).toBeNull();
});
