import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import Emergency from "@/pages/Emergency";
import { authFor } from "@/contexts/AuthContext";
import { RoleID } from "@/queries/users";
import { json, renderWithClient, stubApi } from "@/test/render";

const textTo911 = {
  name: "text-to-911",
  numbers: ["911"],
  esmes: [
    { system_id: "tcc", bound: true },
    { system_id: "tcc2", bound: false },
  ],
  bounce_back: "Text to 911 is not available. Please make a voice call to 911.",
  suspension: null,
  created_at: "2026-11-30T12:00:00.000Z",
};

const emergencySMS = {
  ...textTo911,
  name: "emergency-sms",
  numbers: ["999", "112"],
  esmes: [],
  suspension: {
    at: "2026-11-30T12:10:00.000Z",
    by: "admin@example.com",
    reason: "PSAP maintenance",
  },
};

const record = (id: number) => ({
  id,
  message_id: 100 + id,
  service: "text-to-911",
  imsi: "001010000000001",
  from: "+15551230001",
  number: "911",
  received_at: "2026-11-30T12:00:00.000Z",
  esme: "tcc",
  failovers: 0,
  outcome: id === 1 ? "bounced" : "delivered",
  ...(id === 1 ? { reason: "timeout", bounce_back_message_id: 7 } : {}),
});

type Call = { method: string; path: string; search: string; body?: unknown };

const serve = (
  overrides: Record<string, (url: URL, init?: RequestInit) => Response> = {},
) => {
  const calls: Call[] = [];
  const recorded =
    (route: (url: URL, init?: RequestInit) => Response) =>
    (url: URL, init?: RequestInit) => {
      calls.push({
        method: init?.method ?? "GET",
        path: url.pathname,
        search: url.search,
        ...(init?.body ? { body: JSON.parse(String(init.body)) } : {}),
      });
      return route(url, init);
    };

  const routes: Record<string, (url: URL, init?: RequestInit) => Response> = {
    "/api/v1/emergency/services": () =>
      json(200, { result: { items: [emergencySMS, textTo911] } }),
    "/api/v1/emergency/services/text-to-911/suspend": () =>
      json(200, { result: { message: "Emergency service suspended" } }),
    "/api/v1/emergency/services/emergency-sms/resume": () =>
      json(200, { result: { message: "Emergency service resumed" } }),
    "/api/v1/emergency/texts": (url) =>
      url.searchParams.get("before") === "2"
        ? json(200, { result: { items: [record(1)] } })
        : json(200, {
            result: { items: [record(3), record(2)], next_before: 2 },
          }),
    "/api/v1/messages/retention": (_url, init) =>
      init?.method === "PUT"
        ? json(200, { result: JSON.parse(String(init.body)) })
        : json(200, { result: { days: 30, emergency_records_days: 730 } }),
    "/api/v1/esmes": () =>
      json(200, {
        result: {
          items: [
            {
              system_id: "tcc",
              user: "tcc@example.com",
              allowed_networks: [],
              routes: [],
              created_at: "2026-11-30T12:00:00.000Z",
              sessions: [],
            },
          ],
        },
      }),
    ...overrides,
  };

  vi.stubGlobal(
    "fetch",
    vi.fn(
      stubApi(
        Object.fromEntries(
          Object.entries(routes).map(([path, route]) => [
            path,
            recorded(route),
          ]),
        ),
      ),
    ),
  );

  return calls;
};

const grid = (name: string) => screen.getByRole("grid", { name });

const rowCells = (name: string, text: string) =>
  within(
    within(grid(name))
      .getByText(text)
      .closest(".MuiDataGrid-row") as HTMLElement,
  )
    .getAllByRole("gridcell")
    .map((c) => c.textContent);

const writes = (calls: Call[]) => calls.filter((c) => c.method !== "GET");

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("Emergency services", () => {
  it("lists the services with their ESMEs", async () => {
    serve();

    renderWithClient(<Emergency />);

    await within(
      await screen.findByRole("grid", { name: "Emergency services" }),
    ).findByText("text-to-911");
    expect(rowCells("Emergency services", "text-to-911")).toEqual([
      "text-to-911",
      "911",
      "tcctcc2",
      "Text to 911 is not available. Please make a voice call to 911.",
      "",
    ]);
    expect(
      screen.getByRole("button", { name: "Resume emergency-sms" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Suspend text-to-911" }),
    ).toBeInTheDocument();
  });

  it("counts the bounce-back characters and checks the limits", async () => {
    serve();

    renderWithClient(<Emergency />);

    fireEvent.click(await screen.findByRole("button", { name: "Add Service" }));
    const dialog = await screen.findByRole("dialog");
    const fill = (label: string | RegExp, value: string) =>
      fireEvent.change(within(dialog).getByLabelText(label), {
        target: { value },
      });
    const add = () => within(dialog).getByRole("button", { name: "Add" });

    fill(/^Name/, "text-to-911");
    fill(/^Numbers/, "911");
    fill(/^Bounce-back text/, "Call 911.");
    expect(dialog).toHaveTextContent("GSM 7-bit · 9 of 160 characters");
    expect(add()).toBeEnabled();

    fill(/^Bounce-back text/, "€".repeat(81));
    expect(dialog).toHaveTextContent(
      "Too long for one short message: 162 of 160 GSM 7-bit characters.",
    );
    expect(add()).toBeDisabled();

    fill(/^Bounce-back text/, "Вызовите 911");
    expect(dialog).toHaveTextContent("UCS-2 · 12 of 70 characters");
    expect(add()).toBeEnabled();

    fill(/^Bounce-back text/, "Make a voice call.");
    expect(dialog).toHaveTextContent(
      "The text names none of the service's numbers.",
    );

    fill(/^Numbers/, "911, 911");
    expect(dialog).toHaveTextContent("A number appears twice.");
    expect(add()).toBeDisabled();

    fill(/^Numbers/, "911");
    fill(/^Name/, "Text To 911");
    expect(add()).toBeDisabled();
  });

  it("adds an AML service without a bounce-back", async () => {
    const calls = serve({
      "/api/v1/emergency/services": (_url, init) =>
        init?.method === "POST"
          ? json(201, { result: textTo911 })
          : json(200, { result: { items: [] } }),
    });

    renderWithClient(<Emergency />);

    fireEvent.click(await screen.findByRole("button", { name: "Add Service" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText(/^Name/), {
      target: { value: "aml" },
    });
    fireEvent.change(within(dialog).getByLabelText(/^Numbers/), {
      target: { value: "999, 112" },
    });
    fireEvent.click(within(dialog).getByLabelText(/^AML/));
    expect(within(dialog).getByLabelText(/^Bounce-back text/)).toBeDisabled();
    fireEvent.click(
      await within(dialog).findByRole("button", { name: "Add ESME" }),
    );
    fireEvent.click(screen.getByRole("menuitem", { name: "tcc" }));
    expect(
      within(within(dialog).getByRole("list", { name: "ESMEs" }))
        .getAllByRole("listitem")
        .map((item) => item.textContent),
    ).toEqual(["1. tcc"]);
    expect(within(dialog).getByText("All added")).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Add" }));

    await waitFor(() =>
      expect(writes(calls)).toEqual([
        {
          method: "POST",
          path: "/api/v1/emergency/services",
          search: "",
          body: {
            name: "aml",
            aml: true,
            numbers: ["999", "112"],
            esmes: ["tcc"],
            bounce_back: null,
          },
        },
      ]),
    );
  });

  it("needs a reason to suspend", async () => {
    const calls = serve();

    renderWithClient(<Emergency />);

    fireEvent.click(
      await screen.findByRole("button", { name: "Suspend text-to-911" }),
    );
    const dialog = await screen.findByRole("dialog");
    const suspend = within(dialog).getByRole("button", { name: "Suspend" });
    expect(suspend).toBeDisabled();

    fireEvent.change(within(dialog).getByLabelText(/^Reason/), {
      target: { value: "   " },
    });
    expect(suspend).toBeDisabled();

    fireEvent.change(within(dialog).getByLabelText(/^Reason/), {
      target: { value: " PSAP request " },
    });
    fireEvent.click(suspend);

    await waitFor(() =>
      expect(writes(calls)).toEqual([
        {
          method: "POST",
          path: "/api/v1/emergency/services/text-to-911/suspend",
          search: "",
          body: { reason: "PSAP request" },
        },
      ]),
    );
  });

  it("resumes a suspended service", async () => {
    const calls = serve();

    renderWithClient(<Emergency />);

    fireEvent.click(
      await screen.findByRole("button", { name: "Resume emergency-sms" }),
    );
    fireEvent.click(
      within(await screen.findByRole("dialog")).getByRole("button", {
        name: "Resume",
      }),
    );

    await waitFor(() =>
      expect(writes(calls).map((c) => c.path)).toEqual([
        "/api/v1/emergency/services/emergency-sms/resume",
      ]),
    );
  });

  it("lets a Read Only user see the services only", async () => {
    serve();

    renderWithClient(<Emergency />, authFor("ro@example.com", RoleID.ReadOnly));

    await within(
      await screen.findByRole("grid", { name: "Emergency services" }),
    ).findByText("text-to-911");
    expect(screen.queryByRole("tab")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Suspend text-to-911" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Edit text-to-911" }),
    ).not.toBeInTheDocument();
  });
});

describe("Emergency records", () => {
  const openRecords = async () => {
    renderWithClient(<Emergency />);
    fireEvent.click(await screen.findByRole("tab", { name: "Records" }));
    return screen.findByRole("grid", { name: "Emergency text records" });
  };

  it("lists the records and loads more", async () => {
    serve();

    const table = await openRecords();

    await within(table).findByText("103");
    fireEvent.click(screen.getByRole("button", { name: "Load More" }));
    await within(table).findByText("101");
    expect(rowCells("Emergency text records", "101").slice(1)).toEqual([
      "text-to-911",
      "+15551230001",
      "001010000000001",
      "911",
      "Bounced",
      "Timeout",
      "tcc",
      "0",
      "101",
    ]);
    expect(
      screen.queryByRole("button", { name: "Load More" }),
    ).not.toBeInTheDocument();
  });

  it("filters the records", async () => {
    const calls = serve();

    await openRecords();

    fireEvent.mouseDown(screen.getByLabelText(/^Outcome/));
    fireEvent.click(
      await within(screen.getByRole("listbox")).findByRole("option", {
        name: "Bounced",
      }),
    );
    fireEvent.change(screen.getByLabelText(/^From/), {
      target: { value: "15551230001" },
    });

    await waitFor(() =>
      expect(
        calls
          .filter((c) => c.path === "/api/v1/emergency/texts")
          .map((c) => c.search)
          .at(-1),
      ).toBe("?outcome=bounced&from=%2B15551230001"),
    );

    fireEvent.change(screen.getByLabelText(/^From/), {
      target: { value: "0123" },
    });
    expect(screen.getByText("An E.164 number.")).toBeInTheDocument();
  });

  it("shows and updates the records retention", async () => {
    const calls = serve();

    await openRecords();

    const line = screen.getByTestId("records-retention");
    await waitFor(() => expect(line).toHaveTextContent("Retention: 730 days"));

    fireEvent.click(
      screen.getByRole("button", { name: "edit emergency record retention" }),
    );
    const days = screen.getByRole("spinbutton", { name: "Days" });
    fireEvent.change(days, { target: { value: "0" } });
    expect(screen.getByRole("button", { name: "Update" })).toBeDisabled();

    fireEvent.change(days, { target: { value: "365" } });
    fireEvent.click(screen.getByRole("button", { name: "Update" }));

    await waitFor(() => expect(line).toHaveTextContent("Retention: 365 days"));
    expect(writes(calls)).toEqual([
      {
        method: "PUT",
        path: "/api/v1/messages/retention",
        search: "",
        body: { days: 30, emergency_records_days: 365 },
      },
    ]);
  });
});
