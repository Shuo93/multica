import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Agent } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

const mockIntentNavigate = vi.hoisted(() => vi.fn());
const mockOpenModal = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ agentDetail: (id: string) => `/acme/agents/${id}` }),
}));
vi.mock("@multica/core/api", () => ({ api: {} }));
vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ open: mockOpenModal }) },
}));
vi.mock("../../navigation", () => ({
  AppLink: ({ href, children }: { href: string; children: React.ReactNode }) => (
    <a href={href}>{children}</a>
  ),
  useIntentNavigate: () => mockIntentNavigate,
}));

import { AgentRowActions } from "./agent-row-actions";

const agent = { id: "agent-1", name: "Lambda", archived_at: null } as Agent;

function openMenu(target: Agent = agent) {
  renderWithI18n(
    <QueryClientProvider client={new QueryClient()}>
      <AgentRowActions
        agent={target}
        presence={null}
        canManage={false}
        duplicateHref="/acme/agents/new?duplicate=agent-1"
      />
    </QueryClientProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "Row actions" }));
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe("AgentRowActions", () => {
  it("opens the agent's settings in place", () => {
    openMenu();
    fireEvent.click(screen.getByRole("menuitem", { name: "Settings" }));
    expect(mockIntentNavigate).toHaveBeenCalledWith(
      "/acme/agents/agent-1?view=general",
      "push",
    );
  });

  it("saves the agent as a template", () => {
    openMenu();

    fireEvent.click(screen.getByRole("menuitem", { name: "Save as template..." }));

    expect(mockOpenModal).toHaveBeenCalledWith("save-template", {
      kind: "agent",
      sourceId: "agent-1",
      sourceName: "Lambda",
    });
  });

  it("offers no template save for an archived agent", () => {
    openMenu({ ...agent, archived_at: "2026-06-01T00:00:00Z" });

    expect(
      screen.queryByRole("menuitem", { name: "Save as template..." }),
    ).not.toBeInTheDocument();
  });
});
