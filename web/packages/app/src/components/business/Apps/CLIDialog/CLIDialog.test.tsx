import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createTranslator } from "@/shared/i18n";
import type { AppInstallation, AppDefinition } from "@/api/apps";
import {
  beginScionLogin,
  createAppResource,
  disconnectScionAccount,
  disconnectAgentApp,
  fetchAppResource,
  cancelCLIOperation,
  startCLIOperation,
} from "@/api/apps";
import { CLIDialog } from "./CLIDialog";

vi.mock("@/api/apps", () => ({
  fetchAppResource: vi.fn(),
  beginScionLogin: vi.fn(),
  createAppResource: vi.fn(),
  disconnectScionAccount: vi.fn(),
  disconnectAgentApp: vi.fn(),
  startCLIOperation: vi.fn(),
  cancelCLIOperation: vi.fn(),
}));
const t = createTranslator("en");
const resource: AppInstallation = {
  installation_id: "global-cli",
  agent_id: "",
  app_id: "feishu",
  name: "Feishu",
  kind: "cli",
  revision: 4,
  enabled: true,
  disconnected: false,
  status: "connecting",
  config: {},
  credentials_set: {},
  tools: [],
  created_at: "",
  updated_at: "",
  operation: {
    operation_id: "connect-1",
    session_id: "session-1",
    resource_id: "global-cli",
    resource_revision: 4,
    action: "connect",
    stage: "user_authorization",
    status: "running",
    authorization_url: "https://open.feishu.cn/device",
  },
};
afterEach(() => {
  vi.resetAllMocks();
  vi.useRealTimers();
});
const definition: AppDefinition = {
  app_id: "feishu",
  kind: "cli",
  name: "Feishu",
  description: "Feishu CLI",
  version: "0.1.0",
  interface: {},
  config_schema: {},
  auth_methods: ["command"],
  oauth_supported: true,
};

describe("Feishu CLI authorization", () => {
  it.each([
    ["user_authorization", false, false],
    ["user_authorization", true, false],
    ["applying", true, true],
  ] as const)(
    "shows authorization progress and retains cancellation during %s (user=%s, authorized=%s)",
    async (stage, user, authorized) => {
      const progress: AppInstallation = {
        ...resource,
        authorized,
        operation: { ...resource.operation!, stage },
        auth_status: {
          appId: "cli_test",
          defaultAs: "auto",
          identities: {
            bot: { status: "ready", available: true, verified: true, appName: "Test bot" },
            user: { status: user ? "ready" : "pending", available: user, verified: user, userName: "Test user" },
          },
        },
      };
      vi.mocked(fetchAppResource).mockResolvedValue(progress);
      vi.mocked(cancelCLIOperation).mockResolvedValue(progress.operation!);
      render(<CLIDialog definition={definition} existing={resource} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);
      const progressPanel = await screen.findByLabelText("Authorization progress");
      expect(within(progressPanel).getByText("Test bot")).toBeInTheDocument();
      expect(within(progressPanel).getByText("Test user")).toBeInTheDocument();
      expect(within(progressPanel).getAllByText("Completed")).toHaveLength(user ? 2 : 1);
      if (!user) expect(within(progressPanel).getByText("In progress")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Disconnect" })).not.toBeInTheDocument();
      await userEvent.setup().click(screen.getByRole("button", { name: "Cancel" }));
      expect(cancelCLIOperation).toHaveBeenCalledWith("global-cli", "session-1");
    },
  );
  it("makes the bot the current step before personal authorization begins", async () => {
    const appAuthorization: AppInstallation = {
      ...resource,
      operation: {
        ...resource.operation!,
        stage: "app_authorization",
        authorization_url: "https://feishu.example/app",
      },
      auth_status: {
        appId: "cli_test",
        defaultAs: "auto",
        identities: {
          bot: { status: "pending", available: false },
          user: { status: "pending", available: false },
        },
      },
    };
    vi.mocked(fetchAppResource).mockResolvedValue(appAuthorization);
    render(
      <CLIDialog definition={definition} existing={appAuthorization} t={t} onClose={vi.fn()} onChanged={vi.fn()} />,
    );

    const progressPanel = await screen.findByLabelText("Authorization progress");
    expect(within(progressPanel).getByText("In progress")).toBeInTheDocument();
    expect(within(progressPanel).getByText("Authorization required")).toBeInTheDocument();
  });
  it("disconnects both identities through one action", async () => {
    const connected: AppInstallation = {
      ...resource,
      status: "connected",
      authorized: true,
      operation: undefined,
      auth_status: {
        appId: "cli_test",
        defaultAs: "auto",
        identities: {
          bot: { status: "ready", available: true, verified: true },
          user: { status: "ready", available: true, verified: true },
        },
      },
    };
    vi.mocked(fetchAppResource).mockResolvedValue(connected);
    vi.mocked(startCLIOperation).mockResolvedValue({ ...resource.operation!, action: "disconnect" });
    render(<CLIDialog definition={definition} existing={connected} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);
    await userEvent.setup().click(screen.getByRole("button", { name: "Disconnect" }));
    expect(startCLIOperation).toHaveBeenCalledWith(connected, "disconnect", expect.any(String));
  });
  it("uses the connector authorization result for connection actions", async () => {
    const unverified: AppInstallation = {
      ...resource,
      authorized: false,
      status: "needs_configuration",
      operation: undefined,
      auth_status: {
        appId: "cli_test",
        defaultAs: "auto",
        identities: { bot: { status: "unknown", available: true }, user: { status: "unknown", available: false } },
      },
    };
    vi.mocked(fetchAppResource).mockResolvedValue(unverified);
    render(<CLIDialog definition={definition} existing={unverified} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Connect Feishu" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Disconnect" })).not.toBeInTheDocument();
  });
  it.each([null, []])("renders completed migration with workers %j", async (workers) => {
    const completed: AppInstallation = {
      ...resource,
      status: "connected",
      authorized: true,
      operation: undefined,
      migration: { status: "completed", workers },
    };
    vi.mocked(fetchAppResource).mockResolvedValue(completed);
    render(<CLIDialog definition={definition} existing={completed} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);
    expect(await screen.findByRole("button", { name: "Close" })).toBeEnabled();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
  it("restores the active authorization and keeps it running when the dialog closes", async () => {
    vi.mocked(fetchAppResource).mockResolvedValue(resource);
    const close = vi.fn();
    render(<CLIDialog definition={definition} existing={resource} t={t} onClose={close} onChanged={vi.fn()} />);
    expect(await screen.findByRole("link", { name: "Authorize account" })).toHaveAttribute(
      "href",
      "https://open.feishu.cn/device",
    );
    await userEvent.setup().click(screen.getByRole("button", { name: "Close" }));
    expect(close).toHaveBeenCalledOnce();
    expect(cancelCLIOperation).not.toHaveBeenCalled();
    expect(startCLIOperation).not.toHaveBeenCalled();
  });
  it("cancels the persisted session explicitly", async () => {
    const operation = {
      ...resource.operation!,
      status: "cancelled",
      authorization_url: undefined,
    };
    vi.mocked(fetchAppResource).mockResolvedValue(resource);
    vi.mocked(cancelCLIOperation).mockImplementation(async () => {
      vi.mocked(fetchAppResource).mockResolvedValue({ ...resource, operation });
      return operation;
    });
    render(<CLIDialog definition={definition} existing={resource} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);
    await userEvent.setup().click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(cancelCLIOperation).toHaveBeenCalledWith("global-cli", "session-1"));
    expect(screen.queryByRole("link", { name: "Authorize account" })).not.toBeInTheDocument();
  });
  it.each(["user_authorization", "applying"])(
    "shows the remaining authorization after cancelling %s",
    async (stage) => {
      const zh = createTranslator("zh");
      const progress: AppInstallation = {
        ...resource,
        operation: { ...resource.operation!, stage },
        auth_status: {
          appId: "cli_test",
          defaultAs: "auto",
          identities: {
            bot: { available: true, verified: true, status: "ready" },
            user: { available: stage === "applying", verified: stage === "applying", status: "pending" },
          },
        },
      };
      const cancelled: AppInstallation = {
        ...progress,
        authorized: true,
        status: "connected",
        operation: { ...progress.operation!, status: "cancelled", authorization_url: undefined },
      };
      vi.mocked(fetchAppResource).mockResolvedValue(progress);
      vi.mocked(cancelCLIOperation).mockImplementation(async () => {
        vi.mocked(fetchAppResource).mockResolvedValue(cancelled);
        return cancelled.operation!;
      });
      const changed = vi.fn().mockResolvedValue(undefined);
      render(<CLIDialog definition={definition} existing={progress} t={zh} onClose={vi.fn()} onChanged={changed} />);
      await userEvent.setup().click(screen.getByRole("button", { name: zh("cancel") }));
      await waitFor(() => expect(changed).toHaveBeenCalledOnce());
      expect(screen.getByRole("status")).toHaveTextContent(
        stage === "applying" ? "机器人：已授权 · 个人账号：已授权" : "机器人：已授权 · 个人账号：待授权",
      );
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: zh("appDisconnect") })).toBeEnabled();
    },
  );
  it.each([false, true])(
    "refreshes cancelled authorization before the regular polling tick (pending=%s)",
    async (pending) => {
      vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
      const user = userEvent.setup();
      const cancelled: AppInstallation = {
        ...resource,
        status: "needs_configuration",
        operation: { ...resource.operation!, status: "cancelled", authorization_url: undefined },
      };
      vi.mocked(fetchAppResource).mockResolvedValue(resource);
      vi.mocked(cancelCLIOperation).mockImplementation(async () => {
        if (!pending) vi.mocked(fetchAppResource).mockResolvedValue(cancelled);
        return resource.operation!;
      });
      const changed = vi.fn().mockResolvedValue(undefined);
      render(<CLIDialog definition={definition} existing={resource} t={t} onClose={vi.fn()} onChanged={changed} />);
      await act(async () => {});
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      if (pending) {
        expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
        expect(changed).not.toHaveBeenCalled();
        vi.mocked(fetchAppResource).mockResolvedValue(cancelled);
        await act(async () => {
          await vi.advanceTimersByTimeAsync(100);
        });
      }
      await waitFor(() => expect(changed).toHaveBeenCalledOnce());
      expect(screen.queryByText("In progress")).not.toBeInTheDocument();
      expect(screen.queryByRole("link", { name: "Authorize account" })).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Connect Feishu" })).toBeEnabled();
    },
  );

  it("ignores a resource response started before cancellation", async () => {
    let release!: (value: AppInstallation) => void;
    vi.mocked(fetchAppResource).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          release = resolve;
        }),
    );
    const cancelled: AppInstallation = {
      ...resource,
      status: "needs_configuration",
      operation: { ...resource.operation!, status: "cancelled", authorization_url: undefined },
    };
    vi.mocked(fetchAppResource).mockResolvedValue(cancelled);
    vi.mocked(cancelCLIOperation).mockResolvedValue(resource.operation!);
    render(<CLIDialog definition={definition} existing={resource} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);
    await userEvent.setup().click(screen.getByRole("button", { name: "Cancel" }));
    await screen.findByRole("button", { name: "Connect Feishu" });
    await act(async () => {
      release(resource);
    });
    expect(screen.queryByText("In progress")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Connect Feishu" })).toBeEnabled();
  });
  it("recovers from a failed refresh after cancellation", async () => {
    vi.mocked(fetchAppResource).mockResolvedValue(resource);
    vi.mocked(cancelCLIOperation).mockImplementation(async () => {
      vi.mocked(fetchAppResource).mockRejectedValueOnce(new Error("Resource service unavailable"));
      return resource.operation!;
    });
    const changed = vi.fn();
    render(<CLIDialog definition={definition} existing={resource} t={t} onClose={vi.fn()} onChanged={changed} />);
    await userEvent.setup().click(screen.getByRole("button", { name: "Cancel" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Resource service unavailable");
    expect(screen.getByRole("button", { name: "Cancel" })).toBeEnabled();
    expect(changed).not.toHaveBeenCalled();
  });
  it("stops refreshing a pending cancellation when the dialog unmounts", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    vi.mocked(fetchAppResource).mockResolvedValue(resource);
    vi.mocked(cancelCLIOperation).mockResolvedValue(resource.operation!);
    const { unmount } = render(
      <CLIDialog definition={definition} existing={resource} t={t} onClose={vi.fn()} onChanged={vi.fn()} />,
    );
    await userEvent.setup().click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
    unmount();
    vi.mocked(fetchAppResource).mockClear();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000);
      window.dispatchEvent(new Event("focus"));
      document.dispatchEvent(new Event("visibilitychange"));
    });
    expect(fetchAppResource).not.toHaveBeenCalled();
  });
  it.each([false, true])("disconnects a failed migration before reconnecting (authorized=%s)", async (authorized) => {
    const failed: AppInstallation = {
      ...resource,
      authorized,
      status: "error",
      last_error_code: "migration_failed",
      operation: undefined,
      auth_status: {
        appId: "cli_test",
        defaultAs: "auto",
        identities: {
          bot: { available: authorized, verified: authorized, status: "ready" },
          user: { available: authorized, verified: authorized, status: "ready" },
        },
      },
      migration: {
        status: "waiting_for_legacy_callers",
        workers: [
          { agent_id: "worker", phase: "original", error_code: "migration_failed", verification_pending: false },
        ],
      },
    };
    vi.mocked(fetchAppResource).mockResolvedValue(failed);
    const disconnect = {
      ...resource.operation!,
      action: "disconnect" as const,
      stage: "pending",
      status: "pending" as const,
    };
    vi.mocked(startCLIOperation).mockResolvedValue(disconnect);
    render(<CLIDialog definition={definition} existing={failed} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Historical configuration migration is incomplete. Disconnect and connect again.",
    );
    expect(screen.queryByRole("button", { name: "Connect Feishu" })).not.toBeInTheDocument();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Retry cleanup" }));
    expect(startCLIOperation).toHaveBeenCalledWith(failed, "disconnect", expect.any(String));

    const disconnected: AppInstallation = {
      ...failed,
      authorized: false,
      disconnected: true,
      status: "needs_configuration",
      last_error_code: undefined,
      auth_status: undefined,
      migration: undefined,
      revision: 5,
      operation: { ...disconnect, stage: "completed", status: "completed" },
    };
    vi.mocked(fetchAppResource).mockResolvedValue(disconnected);
    await act(async () => {
      window.dispatchEvent(new Event("focus"));
    });
    expect(await screen.findByRole("button", { name: "Connect Feishu" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Retry cleanup" })).not.toBeInTheDocument();
    vi.mocked(startCLIOperation).mockResolvedValue(resource.operation!);
    await user.click(screen.getByRole("button", { name: "Connect Feishu" }));
    expect(startCLIOperation).toHaveBeenLastCalledWith(disconnected, "connect", expect.any(String));
  });
  it.each([false, true])("offers disconnect retry while cleanup is incomplete (authorized=%s)", async (authorized) => {
    const failed: AppInstallation = {
      ...resource,
      authorized,
      disconnected: !authorized,
      status: "error",
      last_error_code: "cleanup_pending",
      operation: {
        ...resource.operation!,
        action: "disconnect",
        status: "failed",
        failure_stage: "revoking_authorization",
      },
      auth_status: {
        appId: "cli_test",
        defaultAs: "auto",
        identities: {
          bot: { available: authorized, verified: authorized, status: "ready" },
          user: { available: false, status: "pending" },
        },
      },
    };
    vi.mocked(fetchAppResource).mockResolvedValue(failed);
    vi.mocked(startCLIOperation).mockResolvedValue({ ...resource.operation!, action: "disconnect" });
    render(<CLIDialog definition={definition} existing={failed} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Cleanup is incomplete. Retry disconnecting, then connect again.",
    );
    expect(screen.queryByRole("button", { name: "Connect Feishu" })).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("Connection cleanup required");
    expect(screen.getByText("Cleanup did not finish during: Signing out")).toBeVisible();
    expect(screen.queryByRole("region", { name: "Authorization progress" })).not.toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole("button", { name: "Retry cleanup" }));
    expect(startCLIOperation).toHaveBeenCalledWith(failed, "disconnect", expect.any(String));
  });
  it("retries failed Scion Agent bindings through the Agent disconnect API", async () => {
    const scionDefinition = { ...definition, app_id: "scion", name: "Scion" } as AppDefinition;
    const failed: AppInstallation = {
      ...resource,
      installation_id: "scion-global-resource",
      app_id: "scion",
      agent_id: "",
      name: "Scion",
      authorized: true,
      status: "error",
      last_error_code: "cleanup_pending",
      bindings: [
        {
          installation_id: "scion-agent-binding",
          agent_id: "worker",
          enabled: true,
          status: "error",
          tool_count: 0,
        },
      ],
      operation: {
        ...resource.operation!,
        action: "login",
        status: "failed",
        failure_stage: "applying",
      },
    };
    vi.mocked(fetchAppResource).mockResolvedValue(failed);
    vi.mocked(disconnectAgentApp).mockResolvedValue({
      ...failed,
      installation_id: "scion-agent-binding",
      agent_id: "worker",
    });
    render(<CLIDialog definition={scionDefinition} existing={failed} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);

    await userEvent.setup().click(await screen.findByRole("button", { name: "Retry cleanup" }));

    expect(disconnectAgentApp).toHaveBeenCalledWith("worker", "scion-agent-binding");
    expect(disconnectScionAccount).not.toHaveBeenCalled();
    expect(startCLIOperation).not.toHaveBeenCalled();
  });
  it("hides an expired authorization error after a new authorization starts", async () => {
    const expired: AppInstallation = {
      ...resource,
      authorized: false,
      status: "authorization_required",
      last_error_code: "authorization_expired",
      operation: undefined,
    };
    vi.mocked(fetchAppResource).mockResolvedValue(expired);
    vi.mocked(startCLIOperation).mockResolvedValue(resource.operation!);
    render(<CLIDialog definition={definition} existing={expired} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);

    expect(await screen.findByRole("alert")).toHaveTextContent("Authorization expired. Authorize again.");
    await userEvent
      .setup()
      .click(within(screen.getByRole("alert").parentElement!).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole("button", { name: "Connect Feishu" }));

    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
    expect(screen.getByRole("link", { name: "Authorize account" })).toBeInTheDocument();
  });
  it("shows one error when reconnecting to a failed connector also fails", async () => {
    const failed: AppInstallation = {
      ...resource,
      status: "error",
      last_error_code: "cli_operation_failed",
      operation: undefined,
    };
    vi.mocked(fetchAppResource).mockResolvedValue(failed);
    vi.mocked(startCLIOperation).mockRejectedValue(new Error("Retry request failed"));
    render(<CLIDialog definition={definition} existing={failed} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();

    await userEvent.setup().click(screen.getByRole("button", { name: "Connect Feishu" }));
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("Retry request failed"));
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("clears the previous failure while retrying the connection", async () => {
    const failed: AppInstallation = {
      ...resource,
      status: "error",
      last_error_code: "cli_operation_failed",
      operation: undefined,
    };
    vi.mocked(fetchAppResource).mockResolvedValue(failed);
    vi.mocked(startCLIOperation).mockImplementation(async () => {
      vi.mocked(fetchAppResource).mockResolvedValue({ ...failed, operation: resource.operation });
      return resource.operation!;
    });
    render(<CLIDialog definition={definition} existing={failed} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole("button", { name: "Connect Feishu" }));
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
    expect(screen.getByRole("link", { name: "Authorize account" })).toBeInTheDocument();
  });
});

it("creates and authorizes the selected CLI package", async () => {
  const custom: AppInstallation = {
    ...resource,
    app_id: "fixture",
    name: "Fixture CLI",
    status: "needs_configuration",
    operation: undefined,
  };
  vi.mocked(createAppResource).mockResolvedValue(custom);
  vi.mocked(fetchAppResource).mockResolvedValue(custom);
  vi.mocked(startCLIOperation).mockResolvedValue({
    ...resource.operation!,
    authorization_url: "https://example.com/authorize",
  });
  render(
    <CLIDialog
      definition={{ ...definition, app_id: "fixture", name: "Fixture CLI", description: "Use fixture commands." }}
      existing={null}
      t={t}
      onClose={vi.fn()}
      onChanged={vi.fn()}
    />,
  );
  expect(screen.getByRole("heading", { name: "Fixture CLI" })).toBeInTheDocument();
  await userEvent.setup().click(screen.getByRole("button", { name: "Connect" }));
  await waitFor(() =>
    expect(createAppResource).toHaveBeenCalledWith({
      app_id: "fixture",
      kind: "cli",
      name: "Fixture CLI",
      config: {},
      credentials: {},
      connect: false,
    }),
  );
  expect(startCLIOperation).toHaveBeenCalledWith(custom, "connect", expect.any(String));
});

it("starts OpenCSG authorization without choosing a repository", async () => {
  const scion = {
    ...definition,
    app_id: "scion",
    name: "Scion",
    auth_methods: ["opencsg_login"],
    oauth_supported: true,
  };
  const configured: AppInstallation = {
    ...resource,
    app_id: "scion",
    name: "Scion",
    status: "needs_configuration",
    operation: undefined,
  };
  vi.mocked(createAppResource).mockResolvedValue(configured);
  vi.mocked(fetchAppResource).mockResolvedValue(configured);
  vi.mocked(beginScionLogin).mockResolvedValue({ login_url: "https://qa.opencsg.com/api/v1/oauth/authorize" });
  const popup = { location: { href: "about:blank" }, close: vi.fn() } as unknown as Window;
  const openSpy = vi.spyOn(window, "open").mockReturnValue(popup);
  render(<CLIDialog definition={scion} existing={null} t={t} onClose={vi.fn()} onChanged={vi.fn()} />);

  const connect = screen.getByRole("button", { name: "Connect with OpenCSG" });
  expect(connect).toBeEnabled();
  expect(screen.queryByLabelText("CSGScion personal access token")).not.toBeInTheDocument();
  const user = userEvent.setup();
  expect(screen.queryByLabelText("CSGScion repository URL")).not.toBeInTheDocument();
  await user.click(connect);
  await waitFor(() => {
    expect(beginScionLogin).toHaveBeenCalledWith(
      configured.installation_id,
      expect.stringContaining("#/connectors/"),
      { completeInNewTab: true },
    );
  });
  expect(openSpy).toHaveBeenCalledWith("about:blank", "_blank");
  expect(popup.location.href).toBe("https://qa.opencsg.com/api/v1/oauth/authorize");
  expect(startCLIOperation).not.toHaveBeenCalled();
  expect(createAppResource).toHaveBeenCalledWith(expect.objectContaining({ credentials: {} }));
  expect(connect).toBeEnabled();
  openSpy.mockRestore();
});

it("shows the GitHub device code and browser link only while authorization is pending", async () => {
  const pending = {
    ...resource,
    app_id: "github",
    name: "GitHub",
    operation: {
      ...resource.operation!,
      stage: "authorization",
      user_code: "ABCD-1234",
      authorization_url: "https://github.com/login/device",
    },
  };
  vi.mocked(fetchAppResource).mockResolvedValue({
    ...pending,
    authorized: true,
    status: "connected",
    operation: undefined,
  });
  render(
    <CLIDialog
      definition={{ ...definition, app_id: "github", name: "GitHub" }}
      existing={pending}
      t={t}
      onClose={vi.fn()}
      onChanged={vi.fn()}
    />,
  );
  expect(screen.getByText("ABCD-1234")).toBeVisible();
  expect(screen.getByRole("link", { name: "Authorize on GitHub" })).toHaveAttribute(
    "href",
    "https://github.com/login/device",
  );
  expect(await screen.findByRole("button", { name: "Disconnect" })).toBeEnabled();
  expect(screen.queryByText("ABCD-1234")).not.toBeInTheDocument();
});

it("copies just the GitHub device code, reports errors and supports retry", async () => {
  const user = userEvent.setup();
  const pending = {
    ...resource,
    app_id: "github",
    operation: {
      ...resource.operation!,
      stage: "authorization",
      user_code: "ABCD-1234",
      authorization_url: "https://github.com/login/device",
    },
  };
  vi.mocked(fetchAppResource).mockResolvedValue(pending);
  render(
    <CLIDialog
      definition={{ ...definition, app_id: "github", name: "GitHub" }}
      existing={pending}
      t={t}
      onClose={vi.fn()}
      onChanged={vi.fn()}
    />,
  );
  const write = vi.spyOn(navigator.clipboard, "writeText").mockRejectedValueOnce(new Error("denied"));
  try {
    const button = screen.getByRole("button", { name: "Copy" });
    await user.click(button);
    expect(await screen.findByText(t("copyTextFailed"))).toBeVisible();
    await user.click(button);
    expect(write).toHaveBeenLastCalledWith("ABCD-1234");
    expect(await screen.findByRole("button", { name: "Copied" })).toBeVisible();
    expect(screen.queryByText(t("copyTextFailed"))).not.toBeInTheDocument();
  } finally {
    write.mockRestore();
  }
});
