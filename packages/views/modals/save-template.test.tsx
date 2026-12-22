import { act, fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { TemplateDetail } from "@multica/core/templates";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";

const mocks = vi.hoisted(() => ({
  agents: [] as Array<{
    id: string;
    name: string;
    archived_at: string | null;
    skills: Array<{ id: string; restricted?: boolean }>;
  }>,
  squads: [] as Array<{ id: string; name: string }>,
  preview: undefined as unknown,
  previewError: false,
  saveTemplate: vi.fn(),
  saving: false,
  invalidateTemplates: vi.fn(),
  toastSuccess: vi.fn(),
  toastInfo: vi.fn(),
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey?: readonly unknown[] }) => {
    const key = options.queryKey ?? [];
    if (key[0] === "agents") return { data: mocks.agents, isPending: false, isError: false };
    if (key[3] === "export-preview") {
      return {
        data: mocks.preview,
        isError: mocks.previewError,
        error: mocks.previewError ? new Error("squad unavailable") : null,
        isPending: false,
      };
    }
    return { data: mocks.squads, isPending: false, isError: false };
  },
  useQueryClient: () => ({}),
  useMutation: (options: {
    mutationFn: (variables: unknown) => Promise<unknown>;
    onSuccess?: (data: unknown, variables: unknown) => void;
    onError?: (error: unknown, variables: unknown) => void;
  }) => ({
    get isPending() {
      return mocks.saving;
    },
    mutate: (variables: unknown) => {
      mocks.saving = true;
      void Promise.resolve(options.mutationFn(variables)).then(
        (data) => {
          mocks.saving = false;
          options.onSuccess?.(data, variables);
        },
        (error) => {
          mocks.saving = false;
          options.onError?.(error, variables);
        },
      );
    },
  }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ settings: () => "/acme/settings" }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({ queryKey: ["agents"] }),
  squadListOptions: () => ({ queryKey: ["squads"] }),
}));
vi.mock("@multica/core/templates", () => ({
  invalidateTemplates: mocks.invalidateTemplates,
}));
vi.mock("@multica/core/api", () => ({
  api: { saveTemplate: mocks.saveTemplate, getSquadExportPreview: vi.fn() },
  clientErrorMessage: (err: { message?: string; status: number }) =>
    err.status < 500 ? err.message : undefined,
}));
vi.mock("sonner", () => ({
  toast: { success: mocks.toastSuccess, info: mocks.toastInfo },
}));

import { SaveTemplateModal } from "./save-template";

const DETAIL: TemplateDetail = {
  id: "t1",
  kind: "squad",
  name: "Delivery",
  description: "Ships the work.",
  source_type: "squad",
  source_id: "sq-1",
  source_name: "Delivery",
  member_count: 2,
  skill_count: 1,
  size_bytes: 9183,
  applied_count: 0,
  created_by: { id: "user-1", name: "Ada" },
  created_at: "2026-12-21T08:30:00Z",
  updated_at: "2026-12-21T08:30:00Z",
  last_applied_at: null,
  preview: { handoff_mode: "leader", instructions: "Ship it.", members: [], skills: [] },
};

const SQUAD_PREVIEW = {
  squad: { id: "sq-1", name: "Delivery", description: "", handoff_mode: "leader" },
  members: [
    {
      key: "agent:a-lead",
      member_type: "agent",
      member_id: "a-lead",
      name: "Lead",
      role: "Squad Leader",
      is_leader: true,
      is_archived: false,
      accessible: true,
      skill_ids: ["sk-1"],
    },
    {
      key: "agent:a-dev",
      member_type: "agent",
      member_id: "a-dev",
      name: "Dev",
      role: "",
      is_leader: false,
      is_archived: false,
      accessible: true,
      skill_ids: [],
    },
    {
      key: "agent:a-secret",
      member_type: "agent",
      member_id: "a-secret",
      name: "Secret",
      role: "",
      is_leader: false,
      is_archived: false,
      accessible: false,
      skill_ids: [],
    },
    {
      key: "member:u-1",
      member_type: "member",
      member_id: "u-1",
      name: "Alex",
      role: "Approver",
      is_leader: false,
      is_archived: false,
      accessible: false,
      skill_ids: [],
    },
  ],
  skills: [],
};

const AGENTS = [
  { id: "a-lead", name: "Lead", archived_at: null, skills: [{ id: "sk-1", restricted: true }] },
  { id: "a-dev", name: "Dev", archived_at: null, skills: [{ id: "sk-2" }] },
  {
    id: "a-secret",
    name: "Secret",
    archived_at: null,
    skills: [{ id: "sk-9", restricted: true }],
  },
  { id: "a-old", name: "Old", archived_at: "2026-06-01T00:00:00Z", skills: [] },
];

function renderModal(data?: Record<string, unknown> | null) {
  const onClose = vi.fn();
  const push = vi.fn();
  const adapter: NavigationAdapter = {
    push,
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/agents",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
  };
  const view = renderWithI18n(
    <NavigationProvider value={adapter}>
      <SaveTemplateModal onClose={onClose} data={data} />
    </NavigationProvider>,
  );
  return { onClose, push, ...view };
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.agents = AGENTS;
  mocks.squads = [{ id: "sq-1", name: "Delivery" }];
  mocks.preview = undefined;
  mocks.previewError = false;
  mocks.saving = false;
});

describe("SaveTemplateModal with a named source", () => {
  it("names the source and saves the template with the entered name and description", async () => {
    const user = userEvent.setup();
    mocks.saveTemplate.mockResolvedValue({
      template: DETAIL,
      notices: [
        {
          code: "secrets_excluded",
          message: "The source agent had custom_env configured.",
          params: { handle: "delivery-lead", name: "Delivery lead", fields: ["custom_env"] },
        },
        {
          code: "member_archived",
          message: "The archived squad members were left out.",
          params: { handles: ["old-bot", "reviewer"], names: ["Old Bot", "Review"] },
        },
        {
          code: "member_inaccessible",
          message: "Two squad members were left out.",
          params: { count: 2 },
        },
      ],
    });
    const { onClose, push } = renderModal({
      kind: "squad",
      sourceId: "sq-1",
      sourceName: "Delivery",
    });

    expect(screen.getByText('Source: Squad "Delivery"')).toBeInTheDocument();
    expect(screen.getByText("Runtime bindings, environment variables and MCP configs stay out of the template.")).toBeInTheDocument();

    await user.type(screen.getByRole("textbox", { name: "Description" }), "  Ships the work.  ");
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(mocks.saveTemplate).toHaveBeenCalledWith({
      kind: "squad",
      source_id: "sq-1",
      name: "Delivery",
      description: "Ships the work.",
    });
    expect(mocks.toastSuccess).toHaveBeenCalledWith('Saved template "Delivery"');
    expect(mocks.toastInfo.mock.calls).toEqual([
      [
        'The source agent "Delivery lead" ("delivery-lead") had "custom_env" configured. These settings are not part of the template and must be provided again after it is applied.',
      ],
      [
        'Archived squad members that are not the leader were left out of the template: "Old Bot", "Review" ("old-bot", "reviewer").',
      ],
      [
        "Squad members left out of the template because you don't have access to them: 2.",
      ],
    ]);
    expect(mocks.invalidateTemplates).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(push).toHaveBeenCalledWith("/acme/settings?tab=templates&select=t1");
  });

  it("shows the server's sentence for a notice that carries no params", async () => {
    const user = userEvent.setup();
    mocks.saveTemplate.mockResolvedValue({
      template: DETAIL,
      notices: [{ code: "member_inaccessible", message: "One squad member was left out.", params: {} }],
    });
    renderModal({ kind: "agent", sourceId: "a-dev", sourceName: "Dev" });

    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(mocks.toastInfo).toHaveBeenCalledWith("One squad member was left out.");
  });

  it("leaves the description out when it is blank", async () => {
    const user = userEvent.setup();
    mocks.saveTemplate.mockResolvedValue({ template: DETAIL, notices: [] });
    renderModal({ kind: "agent", sourceId: "a-dev", sourceName: "Dev" });

    expect(screen.getByText('Source: Agent "Dev"')).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save" })).not.toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(mocks.saveTemplate).toHaveBeenCalledWith({
      kind: "agent",
      source_id: "a-dev",
      name: "Dev",
    });
    expect(mocks.toastInfo).not.toHaveBeenCalled();
  });

  it("keeps Save disabled until the template has a name", async () => {
    const user = userEvent.setup();
    renderModal({ kind: "agent", sourceId: "a-dev", sourceName: "Dev" });

    await user.clear(screen.getByRole("textbox", { name: "Name" }));

    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  });

  it("counts the members and restricted skills that stay out of a squad template", () => {
    mocks.preview = SQUAD_PREVIEW;
    renderModal({ kind: "squad", sourceId: "sq-1", sourceName: "Delivery" });

    expect(
      screen.getByText("1 member is left out because you don't have access."),
    ).toBeInTheDocument();
    expect(screen.getByText("1 restricted skill is left out.")).toBeInTheDocument();
  });

  it("counts the restricted skills of an agent template", () => {
    renderModal({ kind: "agent", sourceId: "a-secret", sourceName: "Secret" });

    expect(screen.getByText("1 restricted skill is left out.")).toBeInTheDocument();
    expect(
      screen.queryByText(/member is left out because you do not have access/),
    ).not.toBeInTheDocument();
  });

  it("disables Save and shows the reason when the squad source cannot be loaded", () => {
    mocks.previewError = true;
    renderModal({ kind: "squad", sourceId: "sq-1", sourceName: "Delivery" });

    expect(screen.getByRole("alert")).toHaveTextContent("Failed to load template contents");
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  });

  it("shows the server's reason and stays open when saving fails", async () => {
    const user = userEvent.setup();
    mocks.saveTemplate.mockRejectedValue({ message: "squad not found", status: 404 });
    const { onClose } = renderModal({ kind: "squad", sourceId: "sq-1", sourceName: "Delivery" });

    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(screen.getByRole("alert")).toHaveTextContent("squad not found");
    expect(screen.getByRole("button", { name: "Save" })).not.toBeDisabled();
    expect(onClose).not.toHaveBeenCalled();
  });

  it("falls back to a generic reason for a server failure", async () => {
    const user = userEvent.setup();
    mocks.saveTemplate.mockRejectedValue({ message: "db down", status: 500 });
    renderModal({ kind: "squad", sourceId: "sq-1", sourceName: "Delivery" });

    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(screen.getByRole("alert")).toHaveTextContent("Failed to save template");
  });
});

describe("SaveTemplateModal while saving", () => {
  it("locks the dialog until the server answers", async () => {
    const user = userEvent.setup();
    let finish: (value: unknown) => void = () => {};
    mocks.saveTemplate.mockImplementation(
      () => new Promise((resolve) => {
        finish = resolve;
      }),
    );
    const onClose = vi.fn();
    const adapter: NavigationAdapter = {
      push: vi.fn(),
      replace: vi.fn(),
      back: vi.fn(),
      pathname: "/acme/agents",
      searchParams: new URLSearchParams(),
      hash: "",
      getShareableUrl: (path) => path,
    };
    function Harness() {
      const [, redraw] = useState(0);
      return (
        <>
          <button type="button" data-testid="redraw" onClick={() => redraw((count) => count + 1)}>
            redraw
          </button>
          <SaveTemplateModal onClose={onClose} data={{ kind: "agent", sourceId: "a-dev", sourceName: "Dev" }} />
        </>
      );
    }
    renderWithI18n(
      <NavigationProvider value={adapter}>
        <Harness />
      </NavigationProvider>,
    );

    await user.click(screen.getByRole("button", { name: "Save" }));
    await user.click(screen.getByTestId("redraw"));

    expect(screen.getByRole("button", { name: "Saving..." })).toBeDisabled();
    for (const button of screen.getAllByRole("button", { name: "Cancel" })) {
      expect(button).toBeDisabled();
    }
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    expect(onClose).not.toHaveBeenCalled();

    await act(async () => {
      finish({ template: DETAIL, notices: [] });
    });

    expect(onClose).toHaveBeenCalledTimes(1);
  });
});

describe("SaveTemplateModal source picker", () => {
  beforeEach(() => {
    mocks.squads = [{ id: "sq-1", name: "Strike Team" }];
  });

  it("picks a squad or agent as the source and names the template after it", async () => {
    const user = userEvent.setup();
    renderModal();

    await user.click(screen.getByRole("button", { name: "Choose a source..." }));
    await user.click(await screen.findByRole("button", { name: "Strike Team" }));

    expect(screen.getByText('Source: Squad "Strike Team"')).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Name" })).toHaveValue("Strike Team");
  });

  it("lists only agents that are not archived", async () => {
    const user = userEvent.setup();
    renderModal();

    await user.click(screen.getByRole("button", { name: "Choose a source..." }));

    expect(await screen.findByRole("button", { name: "Lead" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Old" })).not.toBeInTheDocument();
  });

  it("searches agents and squads by name", async () => {
    const user = userEvent.setup();
    renderModal();

    await user.click(screen.getByRole("button", { name: "Choose a source..." }));
    await user.type(
      await screen.findByRole("textbox", { name: "Search agents or squads" }),
      "str",
    );

    expect(await screen.findByRole("button", { name: "Strike Team" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Lead" })).not.toBeInTheDocument();
  });

  it("keeps the picker closed when the workspace has no agent or squad to save", () => {
    mocks.agents = [{ id: "a-old", name: "Old", archived_at: "2026-06-01T00:00:00Z", skills: [] }];
    mocks.squads = [];
    renderModal();

    expect(screen.getByRole("button", { name: "Choose a source..." })).toBeDisabled();
  });

  it("opens the picker when the source address carries no kind", () => {
    renderModal({ sourceId: "sq-1" });

    expect(screen.getByRole("button", { name: "Choose a source..." })).toBeInTheDocument();
  });
});
