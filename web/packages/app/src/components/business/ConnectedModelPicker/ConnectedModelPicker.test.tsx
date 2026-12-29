import { render as renderUI, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { TooltipProvider } from "@/components/ui";
import type { ReactElement } from "react";
import { TaskConfigurationToolbar } from "@/components/business/TaskConfigurationToolbar";
import { TaskModelPicker } from "@/components/business/TaskConfigurationToolbar/TaskModelPicker";
import {
  modelProviderSelectOptionsFromCatalog,
  normalizeModelProviderCatalog,
  type ModelProviderSelectOption,
} from "@/models/modelProviders";
import { createTranslator } from "@/shared/i18n";
import { ConnectedModelPicker } from "./ConnectedModelPicker";
const t = createTranslator("en");
const render = (ui: ReactElement) => renderUI(ui, { wrapper: TooltipProvider });

it.each(["task toolbar", "connected models"] as const)(
  "shows quota timing before a keyboard selection in %s",
  async (surface) => {
    const user = userEvent.setup();
    const quotaProvider: ModelProviderSelectOption = {
      id: "quota-provider",
      value: "quota-provider",
      displayName: "Quota provider",
      avatar: "",
      models: ["first-model", "second-model"],
      balance: {
        kind: "quota",
        remaining: 6,
        total: 10,
        expires_at: "2026-12-21T08:00:00Z",
        updated_at: "2026-12-01T08:00:00Z",
      },
    };
    const onChoose = vi.fn().mockResolvedValue(undefined);
    const props = {
      providers: [quotaProvider],
      providerID: quotaProvider.id,
      modelID: "first-model",
      onChoose,
      t,
    };
    render(
      surface === "task toolbar" ? (
        <TaskModelPicker
          {...props}
          agentModelID="first-model"
          agentProviderID={quotaProvider.id}
          followDefault={false}
          disabled={false}
          onFollowDefault={vi.fn().mockResolvedValue(undefined)}
        />
      ) : (
        <ConnectedModelPicker {...props} />
      ),
    );

    const trigger = screen.getByRole("combobox", { name: "Model" });
    trigger.focus();
    await user.keyboard("{Enter}");
    const search = screen.getByRole("combobox", { name: "Search models" });
    expect(search).toHaveFocus();
    await user.type(search, "second-model");
    const group = screen.getByRole("group", { name: "Quota provider" });
    const timing = screen.getByText(/Expires .* · Updated /);
    expect(timing).toBeVisible();
    expect(group).toHaveAccessibleDescription(timing.textContent);
    expect(screen.getByRole("option", { name: /second-model/ })).toBeVisible();
    await user.keyboard("{Escape}");
    expect(search).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
    expect(onChoose).not.toHaveBeenCalled();
  },
);

it("shows a date-only quota expiry once and keeps the other timing details", async () => {
  const user = userEvent.setup();
  const provider = {
    id: "quota-provider",
    value: "quota-provider",
    displayName: "Quota provider",
    avatar: "",
    models: ["first-model"],
    balance: {
      kind: "quota" as const,
      expires_at: "2026-12-21T08:00:00Z",
      reset_at: "2026-12-14T08:00:00Z",
      updated_at: "2026-12-01T08:00:00Z",
    },
  };
  render(
    <ConnectedModelPicker
      providers={[provider]}
      providerID={provider.id}
      modelID="first-model"
      onChoose={vi.fn()}
      t={t}
    />,
  );

  await user.click(screen.getByRole("combobox", { name: "Model" }));
  const group = screen.getByRole("group", { name: "Quota provider" });
  const expiry = within(group).getByText(/^Expires /);
  expect(expiry.closest('[data-role="model-provider-balance"]')).toBeInTheDocument();
  expect(group).toHaveAccessibleDescription(/^Quota resets .* · Updated /);
  expect(group).not.toHaveAccessibleDescription(/Expires/);
});

it("uses only the badge when a quota has only a reset date", async () => {
  const user = userEvent.setup();
  const provider = {
    id: "quota-provider",
    value: "quota-provider",
    displayName: "Quota provider",
    avatar: "",
    models: ["first-model"],
    balance: { kind: "quota" as const, reset_at: "2026-12-14T08:00:00Z" },
  };
  render(
    <ConnectedModelPicker
      providers={[provider]}
      providerID={provider.id}
      modelID="first-model"
      onChoose={vi.fn()}
      t={t}
    />,
  );

  await user.click(screen.getByRole("combobox", { name: "Model" }));
  const group = screen.getByRole("group", { name: "Quota provider" });
  const reset = within(group).getByText(/^Quota resets /);
  expect(reset.closest('[data-role="model-provider-balance"]')).toBeInTheDocument();
  expect(group).not.toHaveAttribute("aria-describedby");
});

it("shows an explicitly configured agent Auto tier when the task follows the agent", () => {
  render(
    <TaskConfigurationToolbar
      agent={{ model_config: { model_provider_id: "opencsg", model_id: "auto", auto_profile: "quality" } }}
      showDirectory={false}
      t={t}
    />,
  );
  expect(screen.getByRole("combobox", { name: "Model" })).toHaveAccessibleDescription("Auto · Quality");
});

it("puts the three recommended Auto tiers ahead of the other recommended models", async () => {
  const user = userEvent.setup();
  const provider = {
    id: "opencsg",
    value: "opencsg",
    displayName: "OpenCSG",
    avatar: "",
    models: [
      "auto",
      "auto:balanced",
      "legacy-model",
      "auto:quality",
      "glm-5.3-flash",
      "auto:economy",
      "qwen3.8-flash",
      "deepseek-v4.1-flash-1017",
      "deepseek-v4.1-flash-1214",
    ],
  };
  const onChoose = vi.fn();
  render(
    <ConnectedModelPicker
      providers={[provider]}
      providerID="opencsg"
      modelID="legacy-model"
      onChoose={onChoose}
      t={t}
    />,
  );
  const trigger = screen.getByRole("combobox", { name: "Model" });
  expect(trigger).toHaveTextContent("legacy-model");
  await user.click(trigger);
  const options = screen.getAllByRole("option");
  expect(options).toHaveLength(8);
  expect(options[0]).toHaveTextContent(/Auto · Economy\s*\(Recommended\)/);
  expect(options[1]).toHaveTextContent(/Auto · Balanced\s*\(Recommended\)/);
  expect(options[2]).toHaveTextContent(/Auto · Quality\s*\(Recommended\)/);
  expect(options[1]).not.toHaveTextContent("Balances cost and capability.");
  expect(options[1]).toHaveAccessibleDescription("Balances cost and capability.");
  expect(options[3]).toHaveTextContent(/qwen3\.8-flash\s*\(Recommended\)/);
  expect(options[4]).toHaveTextContent(/deepseek-v4\.1-flash-1214\s*\(Recommended\)/);
  expect(options[5]).toHaveTextContent(/glm-5\.3-flash\s*\(Recommended\)/);
  expect(screen.getByRole("option", { name: /deepseek-v4\.1-flash-1017/ })).not.toHaveTextContent("Recommended");
  expect(screen.getByRole("option", { name: /legacy-model/ })).toBeVisible();
  await user.click(options[1]);
  expect(onChoose).toHaveBeenCalledWith("opencsg", "auto:balanced");
});

it.each([
  ["https://qa.opencsg.com/aigateway/v1", true],
  ["https://ai.space.opencsg.com/v1", false],
] as const)("shows the environment-specific OpenCSG recommendations for %s", async (baseURL, isQA) => {
  const user = userEvent.setup();
  const qaModels = ["glm-5.2", "deepseek-v4.1-flash", "deepseek-v4-pro"];
  const providers = modelProviderSelectOptionsFromCatalog(
    normalizeModelProviderCatalog({
      providers: [{ id: "opencsg", base_url: baseURL, status: "connected", models: ["auto", ...qaModels] }],
    }),
  );
  render(<ConnectedModelPicker providers={providers} providerID="opencsg" modelID="auto" onChoose={vi.fn()} t={t} />);

  await user.click(screen.getByRole("combobox", { name: "Model" }));
  const options = screen.getAllByRole("option");
  expect(options.map((option) => option.textContent?.includes("(Recommended)"))).toEqual(
    isQA ? [true, true, true, true] : [true, false, false, false],
  );
  for (const [index, model] of qaModels.entries()) {
    expect(options[index + 1]).toHaveTextContent(model);
  }
});

it("shows legacy Auto as the single selected Balanced option on a custom OpenCSG gateway", async () => {
  const user = userEvent.setup();
  const onChoose = vi.fn();
  const provider = {
    id: "staging",
    value: "staging",
    displayName: "Staging",
    avatar: "",
    models: ["auto", "auto:balanced"],
    openCSGGateway: true,
  };
  const picker = (modelID: string) => (
    <ConnectedModelPicker providers={[provider]} providerID="staging" modelID={modelID} onChoose={onChoose} t={t} />
  );
  render(picker("auto"));
  expect(onChoose).not.toHaveBeenCalled();
  const trigger = screen.getByRole("combobox", { name: "Model" });
  expect(trigger).toHaveTextContent("Auto · Balanced");
  await user.click(trigger);
  expect(screen.getAllByRole("option")).toHaveLength(1);
  const balanced = screen.getByRole("option", { name: /Auto · Balanced/ });
  expect(balanced).toHaveAttribute("aria-selected", "true");
  await user.click(balanced);
  expect(onChoose).toHaveBeenCalledWith("staging", "auto:balanced");
});

const providers = [
  {
    id: "api",
    value: "api",
    displayName: "Team API",
    brandName: "智谱 GLM",
    serviceName: "GLM API",
    avatar: "model-providers/zhipu.svg",
    models: ["shared-model"],
  },
  {
    id: "plan",
    value: "plan",
    displayName: "Personal",
    brandName: "智谱 GLM",
    serviceName: "GLM Coding Plan",
    avatar: "model-providers/zhipu.svg",
    models: ["shared-model"],
  },
];
it("distinguishes identical model IDs by service and connection and searches both", async () => {
  const user = userEvent.setup(),
    choose = vi.fn();
  render(
    <ConnectedModelPicker providers={providers} providerID="api" modelID="shared-model" onChoose={choose} t={t} />,
  );
  await user.click(screen.getByRole("combobox", { name: "Model" }));
  expect(screen.getAllByRole("option")).toHaveLength(2);
  expect(screen.getByRole("group", { name: "智谱 GLM" })).toContainElement(screen.getAllByRole("option")[0]);
  expect(screen.getByRole("group", { name: "智谱 GLM" })).toContainElement(screen.getAllByRole("option")[1]);
  await user.type(screen.getByRole("combobox", { name: "Search models" }), "Coding");
  expect(screen.getAllByRole("option")).toHaveLength(1);
  expect(screen.getAllByRole("group", { name: "智谱 GLM" })).toHaveLength(1);
  await user.click(screen.getByRole("option", { name: /GLM Coding Plan/ }));
  expect(choose).toHaveBeenCalledWith("plan", "shared-model");
});
it("retains the saved model when a session update fails", async () => {
  const user = userEvent.setup(),
    choose = vi.fn().mockRejectedValue(new Error("Conversation is busy"));
  render(
    <ConnectedModelPicker providers={providers} providerID="api" modelID="shared-model" onChoose={choose} t={t} />,
  );
  await user.click(screen.getByRole("combobox", { name: "Model" }));
  await user.click(screen.getByRole("option", { name: /GLM Coding Plan/ }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Conversation is busy");
  expect(screen.getByRole("combobox", { name: "Model" })).toHaveTextContent("Team API");
});
it("shows connection names when brand, service and model are identical", async () => {
  const user = userEvent.setup();
  const choose = vi.fn();
  render(
    <ConnectedModelPicker
      providers={providers.map((provider) => ({ ...provider, serviceName: "GLM API" }))}
      providerID="api"
      modelID="shared-model"
      onChoose={choose}
      t={t}
    />,
  );
  await user.click(screen.getByRole("combobox", { name: "Model" }));
  expect(screen.getByRole("option", { name: /shared-model.*Team API/ })).toBeVisible();
  await user.click(screen.getByRole("option", { name: /shared-model.*Personal/ }));
  expect(choose).toHaveBeenCalledWith("plan", "shared-model");
});
it("blocks changes while the caller is working", async () => {
  render(
    <ConnectedModelPicker
      providers={providers}
      providerID="api"
      modelID="shared-model"
      disabled
      onChoose={vi.fn()}
      t={t}
    />,
  );
  expect(screen.getByRole("combobox", { name: "Model" })).toBeDisabled();
});

it("shows the followed model provider icon for the follow-agent option and selected value", async () => {
  const user = userEvent.setup();
  render(
    <ConnectedModelPicker
      providers={providers}
      providerID="api"
      modelID="shared-model"
      followDefault
      onChoose={vi.fn()}
      onFollowDefault={vi.fn()}
      t={t}
    />,
  );
  const trigger = screen.getByRole("combobox", { name: "Model" });
  expect(trigger.querySelector("img.model-option-avatar")).toHaveAttribute("src", "model-providers/zhipu.svg");
  await user.click(trigger);
  expect(
    screen.getByRole("option", { name: /Follow the agent/ }).querySelector("img.model-option-avatar"),
  ).toHaveAttribute("src", "model-providers/zhipu.svg");
});

it("puts each account balance on its group header only, including after filtering", async () => {
  const user = userEvent.setup();
  render(
    <ConnectedModelPicker
      providers={providers.map((provider, index) => ({
        ...provider,
        models: ["shared-model", "search-model"],
        balance: { kind: "balance", currency: "CNY", remaining: index ? 10 : 0 },
      }))}
      providerID="api"
      modelID="shared-model"
      onChoose={vi.fn()}
      t={t}
    />,
  );

  await user.click(screen.getByRole("combobox", { name: "Model" }));
  const team = screen.getByRole("group", { name: /Team API/ });
  const personal = screen.getByRole("group", { name: /Personal/ });
  expect(team).toContainElement(screen.getByText("¥0.00"));
  expect(personal).toContainElement(screen.getByText("¥10.00"));
  for (const option of screen.getAllByRole("option")) expect(option).not.toHaveTextContent("¥");

  await user.type(screen.getByRole("combobox", { name: "Search models" }), "search-model");
  expect(screen.getAllByRole("option")).toHaveLength(2);
  expect(screen.getAllByText("¥0.00")).toHaveLength(1);
  expect(screen.getAllByText("¥10.00")).toHaveLength(1);
});

it.each(["profile", "task toolbar"] as const)(
  "shows balance and quotas only on matching models in %s",
  async (surface) => {
    const user = userEvent.setup();
    const catalog = normalizeModelProviderCatalog({
      providers: [
        {
          id: "opencsg",
          display_name: "OpenCSG",
          status: "connected",
          models: ["plan-model", "empty-model", "other-model"],
          balance: { kind: "balance", remaining: 12.34, currency: "CNY" },
          model_quotas: {
            "plan-model": { remaining: 6, total: 10 },
            "empty-model": { remaining: 0, total: 10 },
          },
        },
      ],
    });
    const props = {
      providers: modelProviderSelectOptionsFromCatalog(catalog),
      providerID: "opencsg",
      modelID: "plan-model",
      onChoose: vi.fn(),
      t,
    };
    render(
      surface === "profile" ? (
        <ConnectedModelPicker {...props} />
      ) : (
        <TaskModelPicker
          {...props}
          agentProviderID="opencsg"
          agentModelID="other-model"
          followDefault={false}
          disabled={false}
          onFollowDefault={vi.fn()}
        />
      ),
    );
    await user.click(screen.getByRole("combobox", { name: "Model" }));
    expect(screen.getByText("¥12.34")).toBeVisible();
    expect(screen.getByRole("option", { name: /plan-model/ })).toHaveTextContent("60% left");
    expect(screen.getByRole("option", { name: /empty-model/ })).toHaveTextContent("0% left");
    expect(screen.getByRole("option", { name: /^other-model/ })).not.toHaveTextContent("% left");
  },
);

it.each(["task", "agent"])("keeps undersized models visible but unselectable in the %s picker", async (surface) => {
  const user = userEvent.setup();
  const providers = modelProviderSelectOptionsFromCatalog(
    normalizeModelProviderCatalog({
      providers: [
        {
          id: "opencsg",
          status: "connected",
          models: ["small", "boundary", "unknown"],
          model_defaults: {
            small: { context_window: 8192, context_source: "provider" },
            boundary: { context_window: 100000, context_source: "provider" },
          },
          model_metadata: { small: { context_window: 200000, context_source: "user" } },
        },
      ],
    }),
  );
  const onChoose = vi.fn().mockResolvedValue(undefined);
  const props = { providers, providerID: "opencsg", modelID: "unknown", onChoose, t };
  render(
    surface === "task" ? (
      <TaskModelPicker
        {...props}
        agentProviderID="opencsg"
        agentModelID="small"
        followDefault={false}
        disabled={false}
        onFollowDefault={vi.fn()}
      />
    ) : (
      <ConnectedModelPicker {...props} />
    ),
  );
  await user.click(screen.getByRole("combobox", { name: "Model" }));
  const row = screen.getByRole("option", { name: /^small/ });
  expect(row).toHaveAttribute("aria-disabled", "true");
  expect(row).toHaveAccessibleDescription(/8,192.*100K/);
  if (surface === "task")
    expect(screen.getByRole("option", { name: /Follow the agent/ })).toHaveAttribute("aria-disabled", "true");
  expect(screen.getByRole("option", { name: /unknown/ })).not.toHaveAttribute("aria-disabled", "true");
  await user.hover(row);
  expect(await screen.findByRole("tooltip")).toHaveTextContent(/8,192.*100K/);
  await user.click(row);
  const search = screen.getByRole("combobox", { name: "Search models" });
  await user.type(search, "small{Enter}");
  expect(onChoose).not.toHaveBeenCalled();
  await user.clear(search);
  await user.type(search, "boundary{Enter}");
  expect(onChoose).toHaveBeenCalledWith("opencsg", "boundary");
});
