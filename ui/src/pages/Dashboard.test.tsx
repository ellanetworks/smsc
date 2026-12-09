import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { authFor } from "@/contexts/AuthContext";
import Dashboard from "@/pages/Dashboard";
import { RoleID } from "@/queries/users";
import { formatDateTime } from "@/utils/dates";
import { json, renderWithClient, stubApi } from "@/test/render";

const ALERT_COLOR = "rgb(198, 40, 40)";

const peer = (host: string, state: string, address: string) => ({
  host,
  realm: "epc.example.org",
  address,
  state,
  applications: ["s6c", "sgd"],
  since: "2026-09-30T12:05:18.843Z",
  configured: false,
});

const diameter = {
  host: "smsc.epc.example.org",
  realm: "epc.example.org",
  peers: [
    peer("hss.epc.example.org", "open", "10.0.0.5"),
    peer("mme.epc.example.org", "down", "10.0.0.6"),
  ],
  routes: [
    {
      realm: "epc.example.org",
      default: false,
      application: "s6c",
      peers: ["hss.epc.example.org"],
    },
  ],
};

const session = {
  bind_type: "transceiver",
  remote_address: "10.0.0.9:40000",
  bound_at: "2026-09-30T12:05:18.843Z",
};

const esme = (systemID: string, sessions: unknown[]) => ({
  system_id: systemID,
  user: "admin@example.com",
  allowed_networks: [],
  created_at: "2026-09-30T12:05:18.843Z",
  sessions,
});

const metrics = `# HELP ellasmsc_messages_pending Pending.
# TYPE ellasmsc_messages_pending gauge
ellasmsc_messages_pending{state="due",type="message"} 2
ellasmsc_messages_pending{state="due",type="status_report"} 1
ellasmsc_messages_pending{state="waiting",type="message"} 40
ellasmsc_messages_pending{state="waiting",type="status_report"} 2
ellasmsc_database_storage_bytes{file="main"} 1048576
ellasmsc_database_storage_bytes{file="wal"} 524288
process_resident_memory_bytes 36700160
process_start_time_seconds 1.7e+09
`;

type Route = (url: URL) => Response;

const emergencyService = (
  name: string,
  bound: boolean,
  suspension: unknown,
) => ({
  name,
  aml: false,
  numbers: ["911"],
  esmes: [{ system_id: "tcc", bound }],
  bounce_back: "Call 911.",
  suspension,
  created_at: "2026-09-30T12:05:18.843Z",
});

const serve = ({
  replaced = 0,
  sso = { enabled: false } as { enabled: boolean; display_name?: string },
  routes = {} as Record<string, Route>,
  encryptionKey = "file" as string | null,
} = {}) => {
  const counts: URL[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(
      stubApi({
        "/api/v1/operator": () =>
          json(200, {
            result: {
              mcc: "001",
              mnc: "01",
              service_centre_address: "+15550000000",
              numbering: {
                country_code: "1",
                national_prefix: "",
                international_prefix: "",
              },
            },
          }),
        "/api/v1/auth/oidc": () => json(200, { result: sso }),
        "/api/v1/status": () =>
          json(200, {
            result: {
              version: "v0.1.5",
              initialized: true,
              encryption_key: encryptionKey,
            },
          }),
        "/api/v1/diameter": () => json(200, { result: diameter }),
        "/api/v1/esmes": () =>
          json(200, {
            result: {
              items: [esme("billing", [session, session]), esme("alerts", [])],
            },
          }),
        "/api/v1/metrics": () => new Response(metrics),
        "/api/v1/messages/counts": (url) => {
          counts.push(url);
          return json(200, {
            result: {
              pending: 10,
              delivered: 80,
              delegated: 0,
              failed: 6,
              expired: 4,
              replaced,
            },
          });
        },
        "/api/v1/diameter/peers": () => json(200, { result: { items: [] } }),
        "/api/v1/emergency/services": () =>
          json(200, {
            result: {
              items: [
                emergencyService("text-to-911", true, null),
                emergencyService("aml", false, null),
              ],
            },
          }),
        "/api/v1/emergency/texts/counts": () =>
          json(200, {
            result: {
              items: [
                { service: "text-to-911", outcome: "delivered", count: 5 },
                { service: "text-to-911", outcome: "bounced", count: 1 },
              ],
            },
          }),
        "/api/v1/readyz": () =>
          json(200, {
            result: { ready: true, checks: [{ name: "database", ok: true }] },
          }),
        ...routes,
      }),
    ),
  );
  return counts;
};

const card = (title: string) =>
  screen
    .getByRole("heading", { level: 3, name: title })
    .closest(".MuiCard-root") as HTMLElement;

function Location() {
  const { pathname, search } = useLocation();
  return <p>At {pathname + search}</p>;
}

const render = (auth = authFor("admin@example.com", RoleID.Admin)) =>
  renderWithClient(
    <MemoryRouter>
      <Routes>
        <Route path="/" element={<Dashboard />} />
        <Route path="*" element={<Location />} />
      </Routes>
    </MemoryRouter>,
    auth,
  );

const systemItem = async (label: string) => {
  const system = await screen.findByRole("region", { name: "System" });
  const dt = await within(system).findByText(label, { selector: "dt" });
  return dt.parentElement as HTMLElement;
};

const systemValue = async (label: string) => {
  const item = await systemItem(label);
  await waitFor(() =>
    expect(item.querySelector(".MuiSkeleton-root")).not.toBeInTheDocument(),
  );
  return item.querySelector("dd")?.textContent;
};

const legend = async () => {
  const list = await screen.findByRole("list", {
    name: "Messages in the last 24 hours",
  });
  return within(list)
    .getAllByRole("link")
    .map((link) => link.getAttribute("aria-label"));
};

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("Dashboard", () => {
  it("groups the cards into Overview, Messages and System", async () => {
    serve();
    render();

    const titles = (section: string) =>
      within(screen.getByRole("region", { name: section }))
        .getAllByRole("heading", { level: 3 })
        .map((h) => h.textContent);

    await within(card("Diameter Peers")).findByText("1/2");
    expect(titles("Overview")).toEqual([
      "Diameter Peers",
      "SMPP",
      "High Availability",
    ]);
    expect(titles("Messages")).toEqual([
      "Last 24 Hours",
      "Delivery Queue",
      "Emergency Texts",
    ]);
    expect(
      within(screen.getByRole("region", { name: "System" }))
        .getAllByRole("term")
        .map((dt) => dt.textContent),
    ).toEqual([
      "Operator ID",
      "Service Centre Address",
      "Encryption Key",
      "Uptime",
      "Process Memory",
      "Database Size",
      "Single Sign-On",
    ]);
  });

  it("shows this SMSC's identity", async () => {
    serve();
    render();

    expect(await systemValue("Operator ID")).toBe("001 / 01");
    expect(await systemValue("Service Centre Address")).toBe("+15550000000");
    expect(await systemValue("Encryption Key")).toBe("File");
  });

  it("counts the open Diameter peers and says whether the HSS is open", async () => {
    serve();
    render();

    expect(
      await within(card("Diameter Peers")).findByText("1/2"),
    ).toBeInTheDocument();
    expect(card("Diameter Peers")).toHaveTextContent("Open · HSS open");
    expect(
      screen.getByRole("link", { name: /Diameter Peers/ }),
    ).toHaveAccessibleDescription("Not open: mme.epc.example.org.");
  });

  it("says when the HSS is down", async () => {
    serve({
      routes: {
        "/api/v1/diameter": () =>
          json(200, {
            result: {
              ...diameter,
              peers: [
                peer("hss.epc.example.org", "down", "10.0.0.5"),
                peer("mme.epc.example.org", "open", "10.0.0.6"),
              ],
            },
          }),
      },
    });
    render();

    expect(
      await within(card("Diameter Peers")).findByText("1/2"),
    ).toBeInTheDocument();
    expect(card("Diameter Peers")).toHaveTextContent("HSS down");
  });

  it("counts the bound ESMEs and their sessions", async () => {
    serve();
    render();

    expect(await within(card("SMPP")).findByText("1/2")).toBeInTheDocument();
    expect(card("SMPP")).toHaveTextContent("Bound · 2 sessions");
  });

  it("counts the messages of the last 24 hours by status", async () => {
    const counts = serve();
    const before = Date.now();
    render();

    expect(await legend()).toEqual([
      "Delivered: 80 (80%)",
      "Pending: 10 (10%)",
      "Failed: 6 (6%)",
      "Expired: 4 (4%)",
    ]);
    expect(screen.getByText("80% delivered")).toBeInTheDocument();
    expect(card("Last 24 Hours")).toHaveTextContent("100 messages");
    expect(screen.queryByRole("progressbar")).not.toBeInTheDocument();
    const start = Date.parse(counts[0].searchParams.get("start") ?? "");
    expect(before - start).toBeGreaterThan(24 * 60 * 60_000 - 1000);
    expect(before - start).toBeLessThan(24 * 60 * 60_000 + 1000);
  });

  it("shows replaced messages only when there are some", async () => {
    serve({ replaced: 5 });
    render();

    expect((await legend()).at(-1)).toBe("Replaced: 5 (5%)");
    expect(screen.getByText("80% delivered")).toBeInTheDocument();
  });

  it("opens the messages of a status in the last 24 hours", async () => {
    serve();
    render();

    await legend();
    fireEvent.click(screen.getByRole("link", { name: "Failed: 6 (6%)" }));

    expect(
      await screen.findByText("At /messages?status=failed&range=24h"),
    ).toBeInTheDocument();
  });

  it("shows the delivery queue and the system", async () => {
    serve();
    render();

    expect(
      await within(card("Delivery Queue")).findByText("3"),
    ).toBeInTheDocument();
    expect(within(card("Delivery Queue")).getByText("42")).toBeInTheDocument();
    expect(await systemValue("Process Memory")).toBe("35 MiB");
    expect(await systemValue("Database Size")).toBe("1.5 MiB");
    expect(await systemValue("Single Sign-On")).toBe("Off");
  });

  it("names the identity provider when single sign-on is on", async () => {
    serve({ sso: { enabled: true, display_name: "Okta" } });
    render();

    expect(await systemValue("Single Sign-On")).toBe("On · Okta");
  });

  it("links the card titles to their pages", async () => {
    serve();
    render();

    await within(card("Diameter Peers")).findByText("1/2");
    expect(
      screen.getByRole("link", { name: /Diameter Peers/ }),
    ).toHaveAttribute("href", "/diameter");
    expect(screen.getByRole("link", { name: /SMPP/ })).toHaveAttribute(
      "href",
      "/smpp",
    );
    expect(screen.getByRole("link", { name: "Last 24 Hours" })).toHaveAttribute(
      "href",
      "/messages?range=24h",
    );
  });

  it("names a configured peer that has not connected by its addresses", async () => {
    serve({
      routes: {
        "/api/v1/diameter": () =>
          json(200, {
            result: {
              ...diameter,
              peers: [
                { ...peer("", "connecting", ""), id: 1, configured: true },
                { ...peer("", "connecting", ""), id: 2, configured: true },
              ],
            },
          }),
        "/api/v1/diameter/peers": () =>
          json(200, {
            result: {
              items: [
                {
                  id: 1,
                  host: "",
                  addresses: ["192.0.2.10"],
                  port: 3868,
                  routes: [],
                },
                {
                  id: 2,
                  host: "",
                  addresses: ["192.0.2.20", "2001:db8::20"],
                  port: 3868,
                  routes: [],
                },
              ],
            },
          }),
      },
    });
    render();

    await within(card("Diameter Peers")).findByText("0/2");
    await waitFor(() =>
      expect(
        screen.getByRole("link", { name: /Diameter Peers/ }),
      ).toHaveAccessibleDescription(
        "Not open: 192.0.2.10, 192.0.2.20, 2001:db8::20.",
      ),
    );
  });

  it("says when there are no peers and no ESMEs", async () => {
    serve({
      routes: {
        "/api/v1/diameter": () =>
          json(200, { result: { ...diameter, peers: [] } }),
        "/api/v1/esmes": () => json(200, { result: { items: [] } }),
      },
    });
    render();

    expect(
      await within(card("Diameter Peers")).findByText("None"),
    ).toBeInTheDocument();
    expect(await within(card("SMPP")).findByText("None")).toBeInTheDocument();
  });

  it("says when there are no messages", async () => {
    serve({
      routes: {
        "/api/v1/messages/counts": () =>
          json(200, {
            result: {
              pending: 0,
              delivered: 0,
              failed: 0,
              expired: 0,
              replaced: 0,
            },
          }),
      },
    });
    render();

    expect(await legend()).toEqual([
      "Delivered: 0 (0%)",
      "Pending: 0 (0%)",
      "Failed: 0 (0%)",
      "Expired: 0 (0%)",
    ]);
    expect(screen.getByText("No messages")).toBeInTheDocument();
  });

  it("says when a card fails to load", async () => {
    serve({
      routes: {
        "/api/v1/messages/counts": () => json(500, { error: "boom" }),
        "/api/v1/metrics": () => new Response("", { status: 500 }),
      },
    });
    render();

    expect(
      await within(card("Last 24 Hours")).findByText("Failed to load data."),
    ).toBeInTheDocument();
    expect(
      await within(card("Delivery Queue")).findByText("Failed to load data."),
    ).toBeInTheDocument();
    expect(await systemValue("Process Memory")).toBe("N/A");
  });

  it("shows N/A for metrics the SMSC does not report", async () => {
    serve({ routes: { "/api/v1/metrics": () => new Response("") } });
    render();

    expect(await systemValue("Process Memory")).toBe("N/A");
    expect(await systemValue("Database Size")).toBe("N/A");
    expect(await systemValue("Uptime")).toBe("N/A");
  });

  it("shows when the SMSC started", async () => {
    serve();
    render();

    expect(await systemValue("Uptime")).toMatch(/^\d+ d \d+ h$/);
    const uptime = await systemItem("Uptime");
    fireEvent.mouseOver(uptime);
    expect(await screen.findByRole("tooltip")).toHaveTextContent(
      `Started ${formatDateTime(new Date(1.7e12).toISOString())}.`,
    );
  });

  it("describes the cards to assistive technologies", async () => {
    serve();
    render();

    expect(await systemValue("Process Memory")).toBe("35 MiB");
    const memory = await systemItem("Process Memory");
    expect(memory).toHaveAttribute("tabindex", "0");
    expect(memory).not.toHaveAttribute("aria-label");
    fireEvent.mouseOver(memory);

    expect(await screen.findByRole("tooltip")).toHaveTextContent(
      "resident set size",
    );
    expect(memory).toHaveAccessibleDescription(/resident set size/);
  });

  it("shows the healthy voters of the cluster", async () => {
    serve({
      routes: {
        "/api/v1/cluster/health": () =>
          json(200, {
            result: {
              state: "healthy",
              total_voters: 3,
              healthy_voters: 3,
              failure_tolerance: 1,
            },
          }),
      },
    });
    render();

    const ratio = await within(card("High Availability")).findByText("3/3");
    expect(getComputedStyle(ratio).color).not.toBe(ALERT_COLOR);
  });

  it("alerts when a voter is unhealthy", async () => {
    serve({
      routes: {
        "/api/v1/cluster/health": () =>
          json(200, {
            result: {
              state: "degraded",
              total_voters: 3,
              healthy_voters: 2,
              failure_tolerance: 0,
            },
          }),
      },
    });
    render();

    const ratio = await within(card("High Availability")).findByText("2/3");
    expect(getComputedStyle(ratio).color).toBe(ALERT_COLOR);
  });

  it.each([
    ["no_leader", "No leader"],
    ["unknown", "Unknown"],
  ] as const)("shows %s cluster health", async (state, label) => {
    serve({
      routes: {
        "/api/v1/cluster/health": () =>
          json(200, { result: { state, total_voters: 3 } }),
      },
    });
    render();

    const text = await within(card("High Availability")).findByText(label);
    expect(getComputedStyle(text).color === ALERT_COLOR).toBe(
      state === "no_leader",
    );
  });

  it("shows one healthy voter on a standalone node", async () => {
    serve({
      routes: {
        "/api/v1/cluster/health": () =>
          json(200, {
            result: {
              state: "healthy",
              total_voters: 1,
              healthy_voters: 1,
              failure_tolerance: 0,
            },
          }),
      },
    });
    render();

    expect(
      await within(card("High Availability")).findByText("1/1"),
    ).toBeInTheDocument();
  });

  it("hides high availability from users who cannot read the cluster", async () => {
    serve();
    render(authFor("ota@example.com", RoleID.Submitter));

    await screen.findByRole("heading", { level: 3, name: "Diameter Peers" });
    expect(
      screen.queryByRole("heading", { level: 3, name: "High Availability" }),
    ).not.toBeInTheDocument();
  });

  it("shows the emergency services ready and the texts of the last 24 hours", async () => {
    serve();
    render();

    const ratio = await within(card("Emergency Texts")).findByText("1/2");
    expect(getComputedStyle(ratio).color).not.toBe(ALERT_COLOR);
    expect(ratio.parentElement).toHaveAccessibleDescription(
      "Not ready: aml (no ESME bound).",
    );
    expect(card("Emergency Texts")).toHaveTextContent("6Texts, 24 h");
    const notDelivered = within(card("Emergency Texts")).getByText("1");
    expect(getComputedStyle(notDelivered).color).toBe(ALERT_COLOR);
    expect(notDelivered.parentElement).toHaveAccessibleDescription(
      /1 bounced back to the phone, 0 failed/,
    );
  });

  it("names suspended emergency services", async () => {
    serve({
      routes: {
        "/api/v1/emergency/services": () =>
          json(200, {
            result: {
              items: [
                emergencyService("text-to-911", true, {
                  at: "2026-09-30T12:05:18.843Z",
                  by: "admin@example.com",
                  reason: "PSAP outage",
                }),
              ],
            },
          }),
      },
    });
    render();

    const ratio = await within(card("Emergency Texts")).findByText("0/1");
    expect(getComputedStyle(ratio).color).toBe(ALERT_COLOR);
    expect(ratio.parentElement).toHaveAccessibleDescription(
      "Not ready: text-to-911 (suspended).",
    );
  });

  it("says when there are no emergency services", async () => {
    serve({
      routes: {
        "/api/v1/emergency/services": () =>
          json(200, { result: { items: [] } }),
      },
    });
    render();

    expect(
      await within(card("Emergency Texts")).findByText("No emergency services"),
    ).toBeInTheDocument();
  });

  it("hides emergency texts from users who cannot read emergency services", async () => {
    serve();
    render(authFor("ota@example.com", RoleID.Submitter));

    await screen.findByRole("heading", { level: 3, name: "Last 24 Hours" });
    expect(
      screen.queryByRole("heading", { level: 3, name: "Emergency Texts" }),
    ).not.toBeInTheDocument();
  });

  it("says when this node is not ready", async () => {
    serve({
      routes: {
        "/api/v1/readyz": () =>
          json(503, {
            result: {
              ready: false,
              checks: [
                { name: "database", ok: true, detail: "" },
                {
                  name: "leader",
                  ok: false,
                  detail: "no contact with a cluster leader",
                },
              ],
            },
          }),
      },
    });
    render();

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("This node is not ready");
    expect(alert).toHaveTextContent("no contact with a cluster leader");
  });

  it("shows no alert when this node is ready", async () => {
    serve();
    render();

    await within(card("Diameter Peers")).findByText("1/2");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it.each([
    ["pkcs11", "HSM"],
    ["file", "File"],
    [null, "N/A"],
  ] as const)("shows the %s encryption key as %s", async (key, label) => {
    serve({ encryptionKey: key });
    render();

    expect(await systemValue("Encryption Key")).toBe(label);
  });
});
