import { render as renderUI, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { TooltipProvider } from "@/components/ui";
import type { ReactElement } from "react";
import { fetchAgentProfileDefaults, updateAgentProfileDefaults } from "@/api/agents";
import { normalizeModelProviderCatalog } from "@/models/modelProviders";
import { createTranslator } from "@/shared/i18n";
import { DefaultModelSettings } from "./DefaultModelSettings";

vi.mock("@/api/agents", () => ({ fetchAgentProfileDefaults: vi.fn(), updateAgentProfileDefaults: vi.fn() }));
const t = createTranslator("zh");
const render = (ui: ReactElement) => renderUI(ui, { wrapper: TooltipProvider });
const defaults = {
  model_provider_id: "opencsg",
  model_id: "auto",
  image_generation: { provider_id: "opencsg", model_id: "image-first" },
  video_generation: null,
};
const catalog = normalizeModelProviderCatalog({
  providers: [
    {
      id: "opencsg",
      display_name: "OpenCSG",
      status: "connected",
      models: ["chat", "auto", "image-first", "video-first"],
      image_models: ["image-first", "image-second"],
      video_models: ["video-first"],
      model_quotas: {
        chat: { remaining: 6, total: 10 },
        "image-first": { remaining: 0, total: 10 },
      },
    },
    { id: "failed", display_name: "Failed", status: "failed", models: ["stale"], image_models: ["stale-image"] },
    { id: "unknown", display_name: "Unknown", status: "unknown", models: ["cached"] },
  ],
});

beforeEach(() => {
  let saved: Awaited<ReturnType<typeof fetchAgentProfileDefaults>> = defaults;
  vi.mocked(fetchAgentProfileDefaults).mockImplementation(async () => saved);
  vi.mocked(updateAgentProfileDefaults).mockImplementation(async ({ kind, provider_id, model_id }) => {
    saved = {
      ...saved,
      ...(kind === "agent"
        ? { model_provider_id: provider_id, model_id }
        : {
            [kind === "image" ? "image_generation" : "video_generation"]: model_id ? { provider_id, model_id } : null,
          }),
    };
    return saved;
  });
});

test("lists connected models by capability and saves an explicit default", async () => {
  const user = userEvent.setup();
  render(<DefaultModelSettings catalog={catalog} t={t} />);
  const agent = screen.getByRole("combobox", { name: "智能体模型" });
  await waitFor(() => expect(agent).toBeEnabled());
  expect(agent).toHaveTextContent("Auto · 均衡");
  await user.click(agent);
  expect(screen.getAllByRole("option")).toHaveLength(3);
  expect(screen.getByRole("option", { name: /chat/ })).toHaveTextContent("剩余 60%");
  expect(screen.getByRole("option", { name: /Auto/ })).not.toHaveTextContent("剩余");
  expect(screen.queryByRole("option", { name: /stale|cached|image-first|video-first/ })).not.toBeInTheDocument();
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("combobox", { name: "图片生成" }));
  expect(screen.getAllByRole("option")).toHaveLength(3);
  expect(screen.getByRole("option", { name: /image-first/ })).toHaveTextContent("剩余 0%");
  await user.click(screen.getByRole("option", { name: /image-second/ }));
  await waitFor(() =>
    expect(updateAgentProfileDefaults).toHaveBeenCalledWith({
      kind: "image",
      provider_id: "opencsg",
      model_id: "image-second",
    }),
  );
  expect(screen.getByRole("combobox", { name: "图片生成" })).toHaveTextContent("image-second");
});

test("displays a stored legacy Auto default as one Balanced option", async () => {
  const user = userEvent.setup();
  const providers = catalog.providers.map((provider) =>
    provider.id === "opencsg" ? { ...provider, models: [...provider.models, "auto:balanced"] } : provider,
  );
  const save = vi.mocked(updateAgentProfileDefaults);
  save.mockClear();
  render(<DefaultModelSettings catalog={{ ...catalog, providers }} t={t} />);
  const agent = screen.getByRole("combobox", { name: "智能体模型" });
  await waitFor(() => expect(agent).toBeEnabled());
  expect(agent).toHaveTextContent("Auto · 均衡");
  expect(save).not.toHaveBeenCalled();
  await user.click(agent);
  expect(screen.getAllByRole("option", { name: /Auto · 均衡/ })).toHaveLength(1);
  await user.click(screen.getByRole("option", { name: /Auto · 均衡/ }));
  expect(save).not.toHaveBeenCalled();
});

test("shows unspecified for every category when all services are unavailable", async () => {
  vi.mocked(fetchAgentProfileDefaults).mockResolvedValue({});
  const user = userEvent.setup();
  render(
    <DefaultModelSettings
      catalog={normalizeModelProviderCatalog({
        providers: [
          { id: "failed", status: "failed", models: ["stale"], image_models: ["image"], video_models: ["video"] },
        ],
      })}
      t={t}
    />,
  );
  for (const control of screen.getAllByRole("combobox")) {
    await waitFor(() => expect(control).toBeEnabled());
    expect(control).toHaveTextContent("不指定");
    await user.click(control);
    expect(screen.getAllByRole("option")).toHaveLength(1);
    await user.keyboard("{Escape}");
  }
});

test("keeps the previous choice after a failed save", async () => {
  vi.mocked(updateAgentProfileDefaults).mockRejectedValue(new Error("save failed"));
  const user = userEvent.setup();
  render(<DefaultModelSettings catalog={catalog} t={t} />);
  const agent = screen.getByRole("combobox", { name: "智能体模型" });
  await waitFor(() => expect(agent).toBeEnabled());
  await user.click(agent);
  await user.click(screen.getByRole("option", { name: /chat/ }));
  await screen.findByRole("alert");
  expect(agent).toHaveTextContent("Auto · 均衡");
});

test("keeps a saved Auto tier visible when the catalog no longer offers it", async () => {
  const user = userEvent.setup();
  vi.mocked(fetchAgentProfileDefaults).mockResolvedValue({ ...defaults, model_id: "auto:balanced" });
  const save = vi.mocked(updateAgentProfileDefaults);
  save.mockClear();
  render(<DefaultModelSettings catalog={catalog} t={t} />);

  const agent = screen.getByRole("combobox", { name: "智能体模型" });
  await waitFor(() => expect(agent).toHaveTextContent("Auto · 均衡（当前不可用）"));
  await user.click(agent);
  expect(screen.getByRole("option", { name: "Auto · 均衡（当前不可用）" })).toHaveAttribute("aria-disabled", "true");
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole("option", { name: /chat/ }));
  expect(save).toHaveBeenCalledWith({ kind: "agent", provider_id: "opencsg", model_id: "chat" });
});

test("explains a small declared window without blocking undeclared or media defaults", async () => {
  const user = userEvent.setup();
  const providers = catalog.providers.map((p) => ({
    ...p,
    model_defaults: {
      chat: { context_source: "provider", context_window: 99999 },
      "image-first": { context_source: "provider", context_window: 8192 },
    },
  }));
  const save = vi.mocked(updateAgentProfileDefaults);
  save.mockClear();
  render(<DefaultModelSettings catalog={{ ...catalog, providers }} t={t} />);
  const agent = screen.getByRole("combobox", { name: "智能体模型" });
  await waitFor(() => expect(agent).toBeEnabled());
  await user.click(agent);
  const row = screen.getByRole("option", { name: /chat/ });
  expect(row).toHaveAttribute("aria-disabled", "true");
  await user.hover(row);
  expect(await screen.findByRole("tooltip")).toHaveTextContent(/99,999.*100K/);
  await user.click(row);
  expect(save).not.toHaveBeenCalled();
  expect(screen.getByRole("option", { name: /Auto/ })).not.toHaveAttribute("aria-disabled", "true");
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("combobox", { name: "图片生成" }));
  expect(screen.getByRole("option", { name: /image-first/ })).not.toHaveAttribute("aria-disabled", "true");
});
