import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { listScionAgents, type ScionRegistryAgent } from "@/api/scionRegistry";
import { createTranslator } from "@/shared/i18n";
import { createQueryWrapper } from "../../../../tests/helpers/queryClient";
import { ScionMemberProfile } from "./ScionProfile";

vi.mock("@/api/scionRegistry", () => ({ listScionAgents: vi.fn() }));

const t = createTranslator("zh");
const remote: ScionRegistryAgent = {
  agent_id: "remote",
  canonical_name: "alice/dev",
  display_name: "dev-1",
  namespace: "alice",
  created_by: "alice",
  description: "远端介绍",
  local_id: "local-dev",
  favorite: true,
  capacity: { online_workers: 1, schedulable_slots: 1 },
  intake: { state: "accepting" },
  repo_scope_policy: { mode: "selected_repos", repos: [{ repo: "acme/demo" }] },
  version_detail: { skills: [{ id: "review", name: "代码评审" }] },
};

function openProfile() {
  const onClose = vi.fn();
  render(
    <MemoryRouter>
      <ScionMemberProfile
        agentID="remote"
        repository="acme/demo"
        trigger={document.createElement("button")}
        onClose={onClose}
        t={t}
      />
    </MemoryRouter>,
    { wrapper: createQueryWrapper().wrapper },
  );
  return { dialog: within(screen.getByRole("dialog", { name: t("scionRemoteProfile") })), onClose };
}

it("shows a read-only profile for the selected registry ID, including for the publisher", async () => {
  vi.mocked(listScionAgents).mockResolvedValueOnce({
    agents: [{ ...remote, agent_id: "other", created_by: "bob" }, remote],
    owner: "alice",
  });
  const { dialog, onClose } = openProfile();
  expect(await dialog.findByText("alice/dev")).toBeVisible();
  expect(listScionAgents).toHaveBeenCalledWith("acme/demo", expect.any(AbortSignal));
  expect(dialog.getByText("远端介绍")).toBeVisible();
  expect(dialog.getByText("代码评审")).toBeVisible();
  expect(dialog.queryByText("bob")).toBeNull();
  expect(dialog.getAllByRole("button")).toHaveLength(1);
  await userEvent.setup().keyboard("{Escape}");
  expect(onClose).toHaveBeenCalledOnce();
});

it("offers retry on failure and never substitutes a same-name profile when access is missing", async () => {
  vi.mocked(listScionAgents)
    .mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValueOnce({ agents: [{ ...remote, agent_id: "other" }], owner: "bob" });
  const { dialog } = openProfile();
  await userEvent.setup().click(await dialog.findByRole("button", { name: t("retry") }));
  expect(await dialog.findByText(t("scionProfileUnavailable"))).toBeVisible();
  expect(dialog.queryByText("远端介绍")).toBeNull();
});
