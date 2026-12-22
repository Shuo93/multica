import userEvent from "@testing-library/user-event";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { TemplateDetail, TemplateSummary } from "@multica/core/templates";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";

const mocks = vi.hoisted(() => ({
  templates: [] as TemplateSummary[],
  list: { isError: false, isPending: false, refetch: vi.fn() },
  detail: null as TemplateDetail | null,
  detailError: false,
  invalidateTemplates: vi.fn(),
  openModal: vi.fn(),
  userId: "user-1",
  role: "member",
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
  api: {
    importTemplate: vi.fn(),
    exportTemplate: vi.fn(),
    updateTemplate: vi.fn(),
    deleteTemplate: vi.fn(),
  },
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey?: readonly unknown[] }) => {
    const [scope, id] = options.queryKey ?? [];
    if (scope === "templates") return { data: mocks.templates, ...mocks.list };
    return {
      data: mocks.detail?.id === id ? mocks.detail : undefined,
      isError: mocks.detailError,
      isPending: false,
    };
  },
  queryOptions: (options: unknown) => options,
  useQueryClient: () => ({ invalidateQueries: vi.fn() }),
  useMutation: (options: {
    mutationFn: (variables: unknown) => Promise<unknown>;
    onSuccess?: (data: unknown, variables: unknown) => void;
    onError?: (error: unknown, variables: unknown) => void;
  }) => ({
    isPending: false,
    mutate: (variables: unknown) => {
      void Promise.resolve(options.mutationFn(variables)).then(
        (data) => options.onSuccess?.(data, variables),
        (error) => options.onError?.(error, variables),
      );
    },
  }),
}));
vi.mock("@multica/core/templates", () => ({
  templateListOptions: () => ({ queryKey: ["templates"] }),
  templateDetailOptions: (_wsId: string, id: string) => ({
    queryKey: ["template-detail", id],
  }),
  invalidateTemplates: mocks.invalidateTemplates,
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ userId: mocks.userId, role: mocks.role, member: null, isLoading: false }),
}));
vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ open: mocks.openModal }) },
}));
vi.mock("@multica/core/api", () => ({
  api: mocks.api,
  clientErrorMessage: (err: { message?: string; status: number }) =>
    err.status < 500 ? err.message : undefined,
}));
vi.mock("sonner", () => ({
  toast: { success: mocks.toastSuccess, error: mocks.toastError },
}));
vi.mock("../../templates/components/template-preview", () => ({
  TemplatePreview: ({ template }: { template: TemplateDetail }) => (
    <div data-testid="template-preview">{template.name}</div>
  ),
}));

import { TemplatesTab } from "./templates-tab";

const SQUAD_TEMPLATE: TemplateSummary = {
  id: "t-squad",
  kind: "squad",
  name: "Delivery",
  description: "Ships the work.",
  source_type: "squad",
  source_id: "sq-1",
  source_name: "Delivery",
  member_count: 2,
  skill_count: 1,
  size_bytes: 9183,
  applied_count: 3,
  created_by: { id: "user-1", name: "Ada" },
  created_at: "2026-12-21T08:30:00Z",
  updated_at: "2026-12-21T08:30:00Z",
  last_applied_at: "2026-12-22T02:11:00Z",
};

const AGENT_TEMPLATE: TemplateSummary = {
  id: "t-agent",
  kind: "agent",
  name: "Tester",
  description: "",
  source_type: "file",
  source_id: null,
  source_name: null,
  member_count: 1,
  skill_count: 0,
  size_bytes: 4210,
  applied_count: 0,
  created_by: { id: "user-2", name: "Bo" },
  created_at: "2026-12-21T09:02:00Z",
  updated_at: "2026-12-21T09:02:00Z",
  last_applied_at: null,
};

const SQUAD_DETAIL: TemplateDetail = {
  ...SQUAD_TEMPLATE,
  preview: {
    handoff_mode: "leader",
    instructions: "Ship it.",
    members: [],
    skills: [],
  },
};

function renderTab(search = "tab=templates") {
  const searchParams = new URLSearchParams(search);
  const replace = vi.fn((url: string) => {
    const next = new URLSearchParams(url.slice(url.indexOf("?") + 1));
    const keys = [...searchParams.keys()];
    for (const key of keys) searchParams.delete(key);
    for (const [key, value] of next) searchParams.append(key, value);
  });
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace,
    back: vi.fn(),
    pathname: "/acme/settings",
    searchParams,
    hash: "",
    getShareableUrl: (path) => path,
  };
  renderWithI18n(
    <NavigationProvider value={adapter}>
      <TemplatesTab />
    </NavigationProvider>,
  );
  return { replace };
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.templates = [SQUAD_TEMPLATE, AGENT_TEMPLATE];
  mocks.list = { isError: false, isPending: false, refetch: vi.fn() };
  mocks.detail = null;
  mocks.detailError = false;
  mocks.userId = "user-1";
  mocks.role = "member";
});

describe("TemplatesTab list", () => {
  it("lists templates with their kind, contents, source and times used", () => {
    renderTab();

    expect(screen.getByRole("heading", { name: "Templates" })).toBeInTheDocument();
    expect(screen.getByText("Delivery")).toBeInTheDocument();
    expect(screen.getByText("Tester")).toBeInTheDocument();
    expect(screen.getByText("2 agents · 1 skill")).toBeInTheDocument();
    expect(screen.getByText("1 agent · 0 skills")).toBeInTheDocument();
    expect(screen.getByText('Squad "Delivery"')).toBeInTheDocument();
    expect(screen.getByText("Imported file")).toBeInTheDocument();
    expect(
      within(screen.getByRole("button", { name: "Delivery" }).parentElement!).getByText("Squad"),
    ).toBeInTheDocument();
    expect(
      within(screen.getByRole("button", { name: "Tester" }).parentElement!).getByText("Agent"),
    ).toBeInTheDocument();
    expect(screen.getByText("3").getAttribute("title")).toMatch(/^(just now|.*ago)$/);
    expect(screen.getByText("0").getAttribute("title")).toBeNull();
    expect(screen.getByRole("tab", { name: /All/ })).toHaveTextContent("2");
    expect(screen.getByRole("tab", { name: /Squads/ })).toHaveTextContent("1");
  });

  it("falls back to the kind when the source no longer has a name", () => {
    mocks.templates = [
      { ...SQUAD_TEMPLATE, source_name: null },
      { ...AGENT_TEMPLATE, source_type: "agent" },
    ];
    renderTab();

    const squadRow = screen.getByRole("button", { name: "Delivery" }).parentElement!;
    expect(within(squadRow).getAllByText("Squad")).toHaveLength(2);
    const agentRow = screen.getByRole("button", { name: "Tester" }).parentElement!;
    expect(within(agentRow).getAllByText("Agent")).toHaveLength(2);
  });

  it("narrows the list to the kind named in the address", () => {
    renderTab("tab=templates&scope=agent");

    expect(screen.getByText("Tester")).toBeInTheDocument();
    expect(screen.queryByText("Delivery")).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Agents/ })).toHaveAttribute("aria-selected", "true");
  });

  it("writes a chosen kind tab to the address", async () => {
    const user = userEvent.setup();
    const { replace } = renderTab();

    await user.click(screen.getByRole("tab", { name: /Squads/ }));

    expect(replace).toHaveBeenLastCalledWith("/acme/settings?tab=templates&scope=squad");
  });

  it("filters by name while typing and clears the filters from the empty state", async () => {
    const user = userEvent.setup();
    const { replace } = renderTab("tab=templates&scope=squad");

    await user.type(screen.getByRole("searchbox", { name: "Search templates" }), "zzz");
    await waitFor(() => expect(screen.getByText("No matching templates")).toBeInTheDocument());

    await user.click(screen.getByRole("button", { name: "Clear filters" }));

    expect(replace).toHaveBeenLastCalledWith("/acme/settings?tab=templates");
    expect(screen.getByRole("searchbox", { name: "Search templates" })).toHaveValue("");
  });

  it("offers import and save when the workspace has no templates", async () => {
    const user = userEvent.setup();
    mocks.templates = [];
    renderTab();

    expect(screen.getByText("No templates yet")).toBeInTheDocument();
    const saveButtons = screen.getAllByRole("button", { name: "Save from existing" });
    expect(saveButtons).toHaveLength(2);

    await user.click(saveButtons[0]!);

    expect(mocks.openModal).toHaveBeenCalledWith("save-template");
  });

  it("shows a load error and retries from it", async () => {
    const user = userEvent.setup();
    mocks.list = { isError: true, isPending: false, refetch: vi.fn() };
    renderTab();

    const alert = screen.getByRole("alert");
    expect(within(alert).getByText("Failed to load templates")).toBeInTheDocument();

    await user.click(within(alert).getByRole("button", { name: "Retry" }));

    expect(mocks.list.refetch).toHaveBeenCalledTimes(1);
  });
});

describe("TemplatesTab row actions", () => {
  it("opens the apply wizard for a template", async () => {
    const user = userEvent.setup();
    renderTab();

    await user.click(screen.getAllByRole("button", { name: "Use" })[0]!);

    expect(mocks.openModal).toHaveBeenCalledWith("apply-template", { templateId: "t-squad" });
  });

  it("exports a template as a file and confirms it", async () => {
    const user = userEvent.setup();
    const createObjectURL = vi.fn(() => "blob:template");
    const revokeObjectURL = vi.fn();
    vi.stubGlobal("URL", Object.assign(URL, { createObjectURL, revokeObjectURL }));
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    mocks.api.exportTemplate.mockResolvedValue({
      blob: new Blob(["zip"]),
      filename: "delivery.squad",
    });
    renderTab();

    await user.click(screen.getAllByRole("button", { name: "Export" })[0]!);

    expect(mocks.api.exportTemplate).toHaveBeenCalledWith("t-squad");
    expect(click).toHaveBeenCalledTimes(1);
    expect(createObjectURL).toHaveBeenCalledTimes(1);
    expect(mocks.toastSuccess).toHaveBeenCalledWith('Exported "Delivery"');
  });

  it("reports a failed export", async () => {
    const user = userEvent.setup();
    mocks.api.exportTemplate.mockRejectedValue({ message: "db down", status: 500 });
    renderTab();

    await user.click(screen.getAllByRole("button", { name: "Export" })[0]!);

    expect(mocks.toastError).toHaveBeenCalledWith("Failed to export template");
  });

  it("opens the template named in the address, scrolls to its row and clears the address when it closes", async () => {
    const user = userEvent.setup();
    const scrollIntoView = vi.fn();
    const originalScrollIntoView = HTMLElement.prototype.scrollIntoView;
    Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
      configurable: true,
      writable: true,
      value: scrollIntoView,
    });
    mocks.templates = [SQUAD_TEMPLATE, AGENT_TEMPLATE];
    mocks.detail = { ...AGENT_TEMPLATE, preview: { handoff_mode: "direct", instructions: "", members: [], skills: [] } };
    const { replace } = renderTab("tab=templates&select=t-agent");

    expect(await screen.findByTestId("template-preview")).toHaveTextContent("Tester");
    expect(replace).not.toHaveBeenCalled();
    expect(scrollIntoView).toHaveBeenCalledTimes(1);
    expect(scrollIntoView.mock.contexts[0]).toBe(screen.getByText("Tester", { selector: "button" }));

    await user.click(screen.getByRole("button", { name: "Close" }));

    expect(screen.queryByTestId("template-preview")).not.toBeInTheDocument();
    expect(replace).toHaveBeenLastCalledWith("/acme/settings?tab=templates");
    Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
      configurable: true,
      writable: true,
      value: originalScrollIntoView,
    });
  });

  it("says so in the preview dialog when a template's contents cannot be loaded", async () => {
    const user = userEvent.setup();
    mocks.detailError = true;
    renderTab();

    await user.click(screen.getByRole("button", { name: "Delivery" }));

    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "Failed to load template contents",
    );
  });

  it("opens a template's contents from its name and selects the row", async () => {
    const user = userEvent.setup();
    mocks.detail = SQUAD_DETAIL;
    const { replace } = renderTab();

    await user.click(screen.getByRole("button", { name: "Delivery" }));

    expect(await screen.findByTestId("template-preview")).toHaveTextContent("Delivery");
    expect(
      within(screen.getByRole("dialog")).getByText("Squad · 2 agents · 1 skill"),
    ).toBeInTheDocument();
    expect(replace).toHaveBeenLastCalledWith("/acme/settings?tab=templates&select=t-squad");

    await user.click(screen.getByRole("button", { name: "Close" }));

    expect(screen.queryByTestId("template-preview")).not.toBeInTheDocument();
    expect(replace).toHaveBeenLastCalledWith("/acme/settings?tab=templates");
  });

  it("imports a package, selects the new template and opens its contents", async () => {
    mocks.templates = [SQUAD_TEMPLATE, AGENT_TEMPLATE, { ...SQUAD_TEMPLATE, id: "t-new", name: "Imported" }];
    mocks.detail = { ...SQUAD_DETAIL, id: "t-new", name: "Imported" };
    mocks.api.importTemplate.mockResolvedValue({
      template: { ...SQUAD_DETAIL, id: "t-new", name: "Imported" },
      notices: [],
    });
    const { replace } = renderTab();

    const file = new File(["zip"], "delivery.squad", { type: "application/zip" });
    fireEvent.change(document.querySelector('input[type="file"]')!, { target: { files: [file] } });

    expect(mocks.api.importTemplate).toHaveBeenCalledTimes(1);
    expect((mocks.api.importTemplate.mock.calls[0]![0] as File).name).toBe("delivery.squad");
    await waitFor(() => expect(screen.getByTestId("template-preview")).toHaveTextContent("Imported"));
    expect(mocks.toastSuccess).toHaveBeenCalledWith('Imported template "Imported"');
    expect(mocks.invalidateTemplates).toHaveBeenCalledTimes(1);
    expect(replace).toHaveBeenLastCalledWith("/acme/settings?tab=templates&select=t-new");
  });

  it("drops the kind tab after an import so that the new template is shown and previewed", async () => {
    mocks.templates = [AGENT_TEMPLATE, { ...SQUAD_TEMPLATE, id: "t-new", name: "Imported" }];
    mocks.detail = { ...SQUAD_DETAIL, id: "t-new", name: "Imported" };
    mocks.api.importTemplate.mockResolvedValue({
      template: { ...SQUAD_DETAIL, id: "t-new", name: "Imported" },
      notices: [],
    });
    const { replace } = renderTab("tab=templates&scope=agent");
    expect(screen.queryByRole("button", { name: "Imported" })).not.toBeInTheDocument();

    const file = new File(["zip"], "delivery.squad", { type: "application/zip" });
    fireEvent.change(document.querySelector('input[type="file"]')!, { target: { files: [file] } });

    expect(await screen.findByTestId("template-preview")).toHaveTextContent("Imported");
    expect(replace).toHaveBeenLastCalledWith("/acme/settings?tab=templates&select=t-new");
  });

  it("rejects a package above the size limit before uploading it", () => {
    renderTab();

    const file = new File(["zip"], "big.squad");
    Object.defineProperty(file, "size", { value: 17 * 1024 * 1024 });
    fireEvent.change(document.querySelector('input[type="file"]')!, { target: { files: [file] } });

    expect(mocks.api.importTemplate).not.toHaveBeenCalled();
    expect(mocks.toastError).toHaveBeenCalledWith("File exceeds the 16 MiB limit");
  });

  it("reports a rejected package with the server's reason", async () => {
    mocks.api.importTemplate.mockRejectedValue({ message: "template_invalid: missing SQUAD.md", status: 400 });
    renderTab();

    const file = new File(["zip"], "bad.squad");
    fireEvent.change(document.querySelector('input[type="file"]')!, { target: { files: [file] } });

    await waitFor(() =>
      expect(mocks.toastError).toHaveBeenCalledWith("template_invalid: missing SQUAD.md"),
    );
  });
});

describe("TemplatesTab management", () => {
  it("keeps rename and delete to the creator", () => {
    renderTab();

    expect(screen.getAllByRole("button", { name: "More actions" })).toHaveLength(1);
  });

  it("offers rename and delete to workspace admins for every template", () => {
    mocks.role = "admin";
    renderTab();

    expect(screen.getAllByRole("button", { name: "More actions" })).toHaveLength(2);
  });

  it("renames a template and updates its description", async () => {
    const user = userEvent.setup();
    mocks.api.updateTemplate.mockResolvedValue(SQUAD_TEMPLATE);
    renderTab();

    await user.click(screen.getByRole("button", { name: "More actions" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename & describe" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("textbox", { name: "Name" })).toHaveValue("Delivery");

    await user.clear(within(dialog).getByRole("textbox", { name: "Name" }));
    await user.type(within(dialog).getByRole("textbox", { name: "Name" }), "Delivery v2");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(mocks.api.updateTemplate).toHaveBeenCalledWith("t-squad", {
      name: "Delivery v2",
      description: "Ships the work.",
    });
    expect(mocks.toastSuccess).toHaveBeenCalledWith("Template updated");
    expect(mocks.invalidateTemplates).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("keeps the rename dialog open and shows the reason when the update fails", async () => {
    const user = userEvent.setup();
    mocks.api.updateTemplate.mockRejectedValue({ message: "name already used", status: 400 });
    renderTab();

    await user.click(screen.getByRole("button", { name: "More actions" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename & describe" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(await within(dialog).findByRole("alert")).toHaveTextContent("name already used");
  });

  it("deletes a template after confirmation", async () => {
    const user = userEvent.setup();
    mocks.api.deleteTemplate.mockResolvedValue(undefined);
    renderTab();

    await user.click(screen.getByRole("button", { name: "More actions" }));
    await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
    const confirm = await screen.findByRole("alertdialog");
    expect(within(confirm).getByText('Delete template "Delivery"?')).toBeInTheDocument();

    await user.click(within(confirm).getByRole("button", { name: "Delete" }));

    expect(mocks.api.deleteTemplate).toHaveBeenCalledWith("t-squad");
    expect(mocks.toastSuccess).toHaveBeenCalledWith('Deleted template "Delivery"');
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
  });
});
