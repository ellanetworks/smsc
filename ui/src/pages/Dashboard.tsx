import type { ReactNode } from "react";
import {
  Alert,
  AlertTitle,
  Box,
  Card,
  type CardProps,
  CardActionArea,
  CardContent,
  CardHeader,
  Skeleton,
  Tooltip,
  Typography,
} from "@mui/material";
import Grid from "@mui/material/Grid";
import { useQuery } from "@tanstack/react-query";
import { Link as RouterLink } from "react-router-dom";
import PageHeader from "@/components/PageHeader";
import { messageStatusColors, messageStatusLabel } from "@/components/chips";
import { useAuth } from "@/contexts/AuthContext";
import {
  type ClusterHealth,
  type ClusterHealthState,
  getClusterHealth,
} from "@/queries/cluster";
import {
  type DiameterPeer,
  getDiameterStatus,
  hssPeers,
  listPeers,
} from "@/queries/diameter";
import {
  type EmergencyService,
  type EmergencyTextCount,
  getEmergencyTextCounts,
  listEmergencyServices,
} from "@/queries/emergency";
import { getMessageCounts, type MessageStatus } from "@/queries/messages";
import { getMetrics, sumOf } from "@/queries/metrics";
import { getOIDCLogin } from "@/queries/oidc";
import { getOperator } from "@/queries/operator";
import { type ESME, listESMEs } from "@/queries/smpp";
import { getReadiness, getStatus } from "@/queries/status";
import { formatDateTime } from "@/utils/dates";

export const DASHBOARD_REFRESH_MS = 5000;

export const COUNTS_REFRESH_MS = 30_000;

const DAY_MS = 24 * 60 * 60 * 1000;

const STATUSES: MessageStatus[] = [
  "pending",
  "delivered",
  "delegated",
  "failed",
  "expired",
  "replaced",
];

const ALWAYS_SHOWN: MessageStatus[] = [
  "delivered",
  "pending",
  "failed",
  "expired",
];

const STATUS_HINTS: Record<MessageStatus, string> = {
  delivered: "A serving node took it, or the ESME acknowledged it.",
  pending: "Not yet delivered, within its validity period.",
  delegated: "Waiting for the ESME with a matching route to take it.",
  failed:
    "Not delivered, and not retried: for example, the recipient is unknown or the ESME rejected it.",
  expired: "Its validity period ended before its delivery.",
  replaced:
    "Replaced by a later message of the same replace type before its delivery.",
};

const nf = new Intl.NumberFormat();

const BYTE_UNITS = ["B", "KiB", "MiB", "GiB", "TiB"];

const sizeFormat = new Intl.NumberFormat(undefined, {
  maximumFractionDigits: 2,
});

const formatBytes = (bytes: number): string => {
  let n = bytes;
  let i = 0;
  while (n >= 1024 && i < BYTE_UNITS.length - 1) {
    n /= 1024;
    i++;
  }
  return `${sizeFormat.format(n)} ${BYTE_UNITS[i]}`;
};

export const formatUptime = (seconds: number): string => {
  const s = Math.max(0, Math.floor(seconds));
  const days = Math.floor(s / 86_400);
  const hours = Math.floor((s % 86_400) / 3600);
  const minutes = Math.floor((s % 3600) / 60);
  if (days > 0) return `${days} d ${hours} h`;
  if (hours > 0) return `${hours} h ${minutes} min`;
  return `${minutes} min`;
};

const lastDayLink = (status?: MessageStatus) =>
  `/messages?${status ? `status=${status}&` : ""}range=24h`;

const headerSx = {
  backgroundColor: "backgroundSubtle",
  borderTopLeftRadius: 8,
  borderTopRightRadius: 8,
  "& .MuiCardHeader-title": { fontWeight: 600, fontSize: "1rem" },
};

const titleLinkSx = {
  textDecoration: "none",
  color: "inherit",
  "&:hover": { textDecoration: "underline" },
};

interface PanelProps extends Omit<CardProps, "title"> {
  title: string;
  to?: string;
  loading?: boolean;
  error?: boolean;
  minHeight?: number;
  alignTop?: boolean;
  action?: ReactNode;
  children?: ReactNode;
}

function Panel({
  title,
  to,
  loading,
  error,
  minHeight = 104,
  alignTop,
  action,
  children,
  ...cardProps
}: PanelProps) {
  return (
    <Card
      {...cardProps}
      sx={{
        height: "100%",
        display: "flex",
        flexDirection: "column",
        borderRadius: 3,
        boxShadow: 2,
      }}
    >
      <CardHeader
        title={
          to ? (
            <Box component={RouterLink} to={to} sx={titleLinkSx}>
              {title}
            </Box>
          ) : (
            title
          )
        }
        action={action}
        slotProps={{ title: { component: "h3" } }}
        sx={headerSx}
      />
      <CardContent
        sx={{
          flexGrow: 1,
          display: "flex",
          alignItems: alignTop ? "flex-start" : "center",
          justifyContent: alignTop ? "flex-start" : "center",
          minHeight,
        }}
      >
        {loading ? (
          <Skeleton
            variant="rounded"
            width={alignTop ? "100%" : 120}
            height={alignTop ? minHeight - 32 : 40}
          />
        ) : error ? (
          <Typography variant="body2" color="error">
            Failed to load data.
          </Typography>
        ) : (
          children
        )}
      </CardContent>
    </Card>
  );
}

interface KpiCardProps {
  title: string;
  hint: string;
  value?: ReactNode;
  caption?: ReactNode;
  loading?: boolean;
  error?: boolean;
  to?: string;
}

function KpiCard({ title, hint, value, caption, to, ...state }: KpiCardProps) {
  const content = (
    <>
      <Box sx={{ textAlign: "center" }}>
        {typeof value === "string" ? (
          <Typography variant="h4">{value}</Typography>
        ) : (
          value
        )}
        {caption && (
          <Typography variant="body2" color="textSecondary" sx={{ mt: 1 }}>
            {caption}
          </Typography>
        )}
      </Box>
    </>
  );

  if (to) {
    return (
      <Tooltip title={hint} arrow describeChild>
        <CardActionArea
          component={RouterLink}
          to={to}
          sx={{ height: "100%", borderRadius: 3 }}
        >
          <Panel title={title} {...state}>
            {content}
          </Panel>
        </CardActionArea>
      </Tooltip>
    );
  }

  return (
    <Tooltip title={hint} arrow describeChild>
      <Panel title={title} tabIndex={0} {...state}>
        {content}
      </Panel>
    </Tooltip>
  );
}

function Stat({
  label,
  value,
  hint,
  color,
}: {
  label: string;
  value: string;
  hint?: string;
  color?: "warning.main" | "error.main";
}) {
  const stat = (
    <Box sx={{ textAlign: "center" }} tabIndex={hint ? 0 : undefined}>
      <Typography variant="h4" sx={{ color }}>
        {value}
      </Typography>
      <Typography variant="body2" color="textSecondary">
        {label}
      </Typography>
    </Box>
  );
  return hint ? (
    <Tooltip title={hint} arrow describeChild>
      {stat}
    </Tooltip>
  ) : (
    stat
  );
}

function Stats({ children }: { children: ReactNode }) {
  return (
    <Box
      sx={{
        display: "flex",
        justifyContent: "space-around",
        flexWrap: "wrap",
        gap: 2,
        width: "100%",
      }}
    >
      {children}
    </Box>
  );
}

function HeaderNote({ children }: { children: ReactNode }) {
  return (
    <Typography variant="body2" color="textSecondary">
      {children}
    </Typography>
  );
}

const ready = (s: EmergencyService) =>
  !s.suspension && s.esmes.some((e) => e.bound);

function emergencyHealth(
  services: EmergencyService[],
  texts: EmergencyTextCount[],
) {
  const readyCount = services.filter(ready).length;
  const notReady = services
    .filter((s) => !ready(s))
    .map((s) => `${s.name} (${s.suspension ? "suspended" : "no ESME bound"})`);
  const sum = (outcome?: EmergencyTextCount["outcome"]) =>
    texts
      .filter((t) => !outcome || t.outcome === outcome)
      .reduce((n, t) => n + t.count, 0);
  const failed = sum("failed");
  const bounced = sum("bounced");
  return {
    ratio: `${readyCount}/${services.length}`,
    ratioColor:
      readyCount === services.length
        ? undefined
        : readyCount === 0
          ? ("error.main" as const)
          : ("warning.main" as const),
    readyHint:
      notReady.length === 0
        ? "Services that are not suspended and have a bound ESME, out of all services."
        : `Not ready: ${notReady.join(", ")}.`,
    texts: sum(),
    notDelivered: failed + bounced,
    notDeliveredHint: `Emergency texts that did not reach an ESME in the last 24 hours: ${nf.format(bounced)} bounced back to the phone, ${nf.format(failed)} failed.`,
  };
}

const segmentColor = (status: MessageStatus) => {
  const color = messageStatusColors[status];
  return color === "default" ? "grey.500" : `${color}.main`;
};

const share = (messages: number, total: number) =>
  total ? Math.round((100 * messages) / total) : 0;

function StatusBreakdown({
  counts,
  total,
}: {
  counts: { status: MessageStatus; messages: number }[];
  total: number;
}) {
  const describe = (c: { status: MessageStatus; messages: number }) =>
    `${messageStatusLabel(c.status)}: ${nf.format(c.messages)} (${share(c.messages, total)}%)`;
  return (
    <Box sx={{ width: "100%" }}>
      <Box
        aria-hidden
        sx={{
          display: "flex",
          gap: "2px",
          height: 8,
          borderRadius: 4,
          overflow: "hidden",
          bgcolor: "action.hover",
          mb: 2,
        }}
      >
        {counts
          .filter((c) => c.messages > 0)
          .map((c) => (
            <Tooltip key={c.status} title={describe(c)} arrow>
              <Box
                sx={{
                  flexGrow: c.messages,
                  flexBasis: 0,
                  bgcolor: segmentColor(c.status),
                }}
              />
            </Tooltip>
          ))}
      </Box>
      <Box
        component="ul"
        aria-label="Messages in the last 24 hours"
        sx={{
          m: 0,
          p: 0,
          listStyle: "none",
          display: "flex",
          flexWrap: "wrap",
          columnGap: 3,
          rowGap: 1,
        }}
      >
        {counts.map((c) => (
          <li key={c.status}>
            <Tooltip title={STATUS_HINTS[c.status]} arrow describeChild>
              <Box
                component={RouterLink}
                to={lastDayLink(c.status)}
                aria-label={describe(c)}
                sx={{
                  ...titleLinkSx,
                  display: "inline-flex",
                  alignItems: "center",
                  gap: 1,
                }}
              >
                <Box
                  aria-hidden
                  sx={{
                    width: 8,
                    height: 8,
                    borderRadius: "50%",
                    bgcolor: segmentColor(c.status),
                  }}
                />
                <Typography variant="body2" color="textSecondary">
                  {messageStatusLabel(c.status)}
                </Typography>
                <Typography variant="body2" sx={{ fontWeight: 600 }}>
                  {nf.format(c.messages)}
                </Typography>
              </Box>
            </Tooltip>
          </li>
        ))}
      </Box>
    </Box>
  );
}

function Section({
  title,
  first,
  children,
}: {
  title: string;
  first?: boolean;
  children: ReactNode;
}) {
  return (
    <Box component="section" aria-label={title}>
      <Typography variant="h5" component="h2" sx={{ mt: first ? 0 : 3, mb: 2 }}>
        {title}
      </Typography>
      <Grid container spacing={4} sx={{ alignItems: "stretch" }}>
        {children}
      </Grid>
    </Box>
  );
}

function SystemItem({
  label,
  hint,
  loading,
  children,
}: {
  label: string;
  hint: string;
  loading?: boolean;
  children: ReactNode;
}) {
  return (
    <Tooltip title={hint} arrow describeChild>
      <Grid size={{ xs: 6, sm: 4, md: "grow" }} tabIndex={0}>
        <Typography component="dt" variant="body2" color="textSecondary">
          {label}
        </Typography>
        <Typography
          component="dd"
          variant="body1"
          sx={{ m: 0, overflowWrap: "anywhere" }}
        >
          {loading ? <Skeleton width={80} /> : children}
        </Typography>
      </Grid>
    </Tooltip>
  );
}

const ENCRYPTION_KEYS: Record<string, { label: string; hint: string }> = {
  file: {
    label: "File",
    hint: "A key file protects the stored message content and secrets.",
  },
  pkcs11: {
    label: "HSM",
    hint: "A key on an HSM protects the stored message content and secrets. The key never leaves the HSM.",
  },
};

const TILE = { xs: 12, sm: "grow" } as const;

const HALF = { xs: 12, md: "grow" } as const;

const lastDayStart = () => new Date(Date.now() - DAY_MS).toISOString();

const SINGLE_NODE_HINT =
  "A single node. Add nodes to keep the SMSC working when one fails.";

const HA_HINTS: Record<ClusterHealthState, string> = {
  healthy: "Healthy voters out of the cluster's total.",
  degraded: "At least one voter is unhealthy.",
  no_leader:
    "No node holds leadership. The cluster cannot accept writes until enough voters recover.",
  unknown: "Cluster health could not be read from the leader.",
};

function clusterHealth(health?: ClusterHealth): {
  hint: string;
  value: ReactNode;
} {
  if (!health || health.state === "unknown") {
    return {
      hint: HA_HINTS.unknown,
      value: (
        <Typography variant="h4" color="textSecondary">
          Unknown
        </Typography>
      ),
    };
  }
  if (health.state === "no_leader") {
    return {
      hint: HA_HINTS.no_leader,
      value: <Ratio value="No leader" color="error.main" />,
    };
  }
  const single = health.state === "healthy" && health.total_voters === 1;
  return {
    hint: single ? SINGLE_NODE_HINT : HA_HINTS[health.state],
    value: (
      <Ratio
        value={`${health.healthy_voters ?? 0}/${health.total_voters}`}
        color={health.state === "healthy" ? undefined : "error.main"}
      />
    ),
  };
}

function Ratio({
  value,
  color,
}: {
  value: string;
  color?: "warning.main" | "error.main";
}) {
  return (
    <Typography variant="h4" sx={{ color }}>
      {value}
    </Typography>
  );
}

function peersHealth(
  peers: DiameterPeer[],
  hss: string[],
  nameOf: (peer: DiameterPeer) => string,
): { hint: string; value: ReactNode; caption?: string } {
  if (peers.length === 0) {
    return { hint: "No Diameter peers are configured.", value: "None" };
  }
  const notOpen = peers.filter((p) => p.state !== "open");
  const hssOpen = peers.some((p) => p.state === "open" && hss.includes(p.host));
  const color =
    notOpen.length === 0
      ? undefined
      : notOpen.length === peers.length || (hss.length > 0 && !hssOpen)
        ? "error.main"
        : "warning.main";
  const hssCaption =
    hss.length === 0 ? "No HSS route" : hssOpen ? "HSS open" : "HSS down";
  return {
    hint:
      notOpen.length === 0
        ? "Peers with an open connection out of all peers."
        : `Not open: ${notOpen.map(nameOf).join(", ")}.`,
    value: (
      <Ratio
        value={`${peers.length - notOpen.length}/${peers.length}`}
        color={color}
      />
    ),
    caption: `Open · ${hssCaption}`,
  };
}

function esmesHealth(esmes: ESME[]): {
  hint: string;
  value: ReactNode;
  caption?: string;
} {
  if (esmes.length === 0) {
    return { hint: "No ESMEs are configured.", value: "None" };
  }
  const bound = esmes.filter((e) => e.sessions.length > 0).length;
  const sessions = esmes.reduce((n, e) => n + e.sessions.length, 0);
  return {
    hint: "ESMEs with at least one bound session out of all ESMEs.",
    value: <Ratio value={`${bound}/${esmes.length}`} />,
    caption: `Bound · ${nf.format(sessions)} ${sessions === 1 ? "session" : "sessions"}`,
  };
}

export default function Dashboard() {
  const auth = useAuth();

  const smscStatus = useQuery({ queryKey: ["status"], queryFn: getStatus });
  const operator = useQuery({ queryKey: ["operator"], queryFn: getOperator });
  const sso = useQuery({ queryKey: ["oidcLogin"], queryFn: getOIDCLogin });
  const diameter = useQuery({
    queryKey: ["diameter"],
    queryFn: getDiameterStatus,
    refetchInterval: DASHBOARD_REFRESH_MS,
  });
  const esmes = useQuery({
    queryKey: ["esmes"],
    queryFn: listESMEs,
    refetchInterval: DASHBOARD_REFRESH_MS,
  });
  const metrics = useQuery({
    queryKey: ["metrics"],
    queryFn: getMetrics,
    refetchInterval: DASHBOARD_REFRESH_MS,
  });
  const counts = useQuery({
    queryKey: ["messages", "counts", "lastDay"],
    queryFn: () => getMessageCounts({ start: lastDayStart() }),
    refetchInterval: COUNTS_REFRESH_MS,
  });
  const emergencyServices = useQuery({
    queryKey: ["emergency", "services"],
    queryFn: listEmergencyServices,
    refetchInterval: DASHBOARD_REFRESH_MS,
    enabled: auth.can("emergency:read"),
  });
  const emergencyTexts = useQuery({
    queryKey: ["emergency", "texts", "counts", "lastDay"],
    queryFn: () => getEmergencyTextCounts(lastDayStart()),
    refetchInterval: COUNTS_REFRESH_MS,
    enabled: auth.can("emergency:read"),
  });
  const readiness = useQuery({
    queryKey: ["readiness"],
    queryFn: getReadiness,
    refetchInterval: DASHBOARD_REFRESH_MS,
  });
  const cluster = useQuery({
    queryKey: ["cluster-health"],
    queryFn: getClusterHealth,
    refetchInterval: DASHBOARD_REFRESH_MS,
    enabled: auth.can("cluster:read"),
  });
  const configured = useQuery({
    queryKey: ["diameter", "peers"],
    queryFn: listPeers,
    refetchInterval: DASHBOARD_REFRESH_MS,
  });

  const peers = diameter.data?.peers ?? [];
  const hss = diameter.data ? hssPeers(diameter.data) : [];
  const addressesOf = new Map(
    (configured.data ?? []).map((p) => [p.id, p.addresses.join(", ")]),
  );
  const peerName = (peer: DiameterPeer) =>
    peer.host ||
    peer.address ||
    (peer.id !== undefined && addressesOf.get(peer.id)) ||
    "unknown peer";
  const diameterHealth = peersHealth(peers, hss, peerName);
  const smppHealth = esmesHealth(esmes.data ?? []);

  const samples = metrics.data ?? [];
  const due = sumOf(samples, "ellasmsc_messages_pending", { state: "due" });
  const waiting = sumOf(samples, "ellasmsc_messages_pending", {
    state: "waiting",
  });
  const memory = sumOf(samples, "process_resident_memory_bytes");
  const database = sumOf(samples, "ellasmsc_database_storage_bytes");
  const startedAt = sumOf(samples, "process_start_time_seconds");

  const byStatus = counts.data;
  const statuses: MessageStatus[] = byStatus
    ? [
        ...ALWAYS_SHOWN,
        ...(byStatus.delegated > 0 ? ["delegated" as const] : []),
        ...(byStatus.replaced > 0 ? ["replaced" as const] : []),
      ]
    : [];
  const total = byStatus
    ? STATUSES.reduce((sum, status) => sum + (byStatus[status] ?? 0), 0)
    : 0;
  const emergency = emergencyHealth(
    emergencyServices.data ?? [],
    emergencyTexts.data ?? [],
  );
  const failingChecks = readiness.data?.ready
    ? []
    : (readiness.data?.checks ?? []).filter((c) => !c.ok);
  const counted = byStatus ? total - byStatus.replaced : 0;
  const statusCounts = byStatus
    ? statuses.map((status) => ({ status, messages: byStatus[status] }))
    : [];

  const failedToLoad = (q: { error: Error | null; data: unknown }) =>
    !!q.error && q.data === undefined;
  const metricCard = {
    loading: metrics.isPending,
    error: failedToLoad(metrics),
  };

  return (
    <Box component="section" aria-labelledby="dashboard-title">
      <PageHeader id="dashboard-title" title="Dashboard" />

      {failingChecks.length > 0 && (
        <Alert severity="error" sx={{ mb: 3 }}>
          <AlertTitle>This node is not ready</AlertTitle>
          {failingChecks.map((c) => (
            <div key={c.name}>{c.detail || c.name}</div>
          ))}
        </Alert>
      )}

      <Section title="Overview" first>
        <Grid size={TILE}>
          <KpiCard
            title="Diameter Peers"
            hint={diameterHealth.hint}
            loading={diameter.isPending}
            error={failedToLoad(diameter)}
            value={diameterHealth.value}
            caption={diameterHealth.caption}
            to="/diameter"
          />
        </Grid>
        <Grid size={TILE}>
          <KpiCard
            title="SMPP"
            hint={smppHealth.hint}
            loading={esmes.isPending}
            error={failedToLoad(esmes)}
            value={smppHealth.value}
            caption={smppHealth.caption}
            to="/smpp"
          />
        </Grid>
        {auth.can("cluster:read") && (
          <Grid size={TILE}>
            <KpiCard
              title="High Availability"
              hint={clusterHealth(cluster.data).hint}
              loading={cluster.isPending}
              error={failedToLoad(cluster)}
              value={clusterHealth(cluster.data).value}
              to="/cluster"
            />
          </Grid>
        )}
      </Section>

      <Section title="Messages">
        <Grid size={12}>
          <Panel
            title="Last 24 Hours"
            to={lastDayLink()}
            loading={counts.isPending}
            error={failedToLoad(counts)}
            action={
              byStatus && (
                <HeaderNote>
                  {`${nf.format(total)} ${total === 1 ? "message" : "messages"}`}
                </HeaderNote>
              )
            }
          >
            <Box sx={{ width: "100%" }}>
              <Tooltip
                title="Delivered messages out of all the messages of the last 24 hours, replaced messages excluded."
                arrow
                describeChild
              >
                <Typography
                  variant="h5"
                  component="p"
                  tabIndex={0}
                  sx={{ mb: 1.5, width: "fit-content" }}
                >
                  {counted
                    ? `${share(byStatus?.delivered ?? 0, counted)}% delivered`
                    : "No messages"}
                </Typography>
              </Tooltip>
              <StatusBreakdown counts={statusCounts} total={total} />
            </Box>
          </Panel>
        </Grid>
        <Grid size={HALF}>
          <Tooltip
            title="Due: being delivered now; a growing number means delivery is falling behind. Waiting: held for a retry or until the phone is reachable."
            arrow
            describeChild
          >
            <Panel title="Delivery Queue" tabIndex={0} {...metricCard}>
              <Stats>
                <Stat label="Due" value={nf.format(due ?? 0)} />
                <Stat label="Waiting" value={nf.format(waiting ?? 0)} />
              </Stats>
            </Panel>
          </Tooltip>
        </Grid>
        {auth.can("emergency:read") && (
          <Grid size={HALF}>
            <Panel
              title="Emergency Texts"
              to="/emergency"
              loading={emergencyServices.isPending || emergencyTexts.isPending}
              error={
                failedToLoad(emergencyServices) || failedToLoad(emergencyTexts)
              }
            >
              {emergencyServices.data?.length === 0 ? (
                <Typography variant="body2" color="textSecondary">
                  No emergency services
                </Typography>
              ) : (
                <Stats>
                  <Stat
                    label="Services Ready"
                    hint={emergency.readyHint}
                    value={emergency.ratio}
                    color={emergency.ratioColor}
                  />
                  <Stat
                    label="Texts, 24 h"
                    hint="Emergency texts received in the last 24 hours."
                    value={nf.format(emergency.texts)}
                  />
                  <Stat
                    label="Not Delivered, 24 h"
                    hint={emergency.notDeliveredHint}
                    value={nf.format(emergency.notDelivered)}
                    color={emergency.notDelivered ? "error.main" : undefined}
                  />
                </Stats>
              )}
            </Panel>
          </Grid>
        )}
      </Section>

      <Section title="System">
        <Grid size={12}>
          <Card sx={{ borderRadius: 3, boxShadow: 2, p: 2 }}>
            <Grid container spacing={2} component="dl" sx={{ m: 0 }}>
              <SystemItem
                label="Operator ID"
                hint="MCC and MNC of the operator of this SMSC."
                loading={operator.isPending}
              >
                {operator.data
                  ? `${operator.data.mcc} / ${operator.data.mnc}`
                  : "N/A"}
              </SystemItem>
              <SystemItem
                label="Service Centre Address"
                hint="Number of the SMSC that phones have as SMSC number."
                loading={operator.isPending}
              >
                {operator.data?.service_centre_address ?? "N/A"}
              </SystemItem>
              <SystemItem
                label="Encryption Key"
                hint={
                  ENCRYPTION_KEYS[smscStatus.data?.encryption_key ?? ""]
                    ?.hint ?? "Where the encryption key of this SMSC is."
                }
                loading={smscStatus.isPending}
              >
                {ENCRYPTION_KEYS[smscStatus.data?.encryption_key ?? ""]
                  ?.label ?? "N/A"}
              </SystemItem>
              <SystemItem
                label="Uptime"
                hint={
                  startedAt === undefined
                    ? "Time since the SMSC process was started."
                    : `Started ${formatDateTime(new Date(startedAt * 1000).toISOString())}.`
                }
                loading={metrics.isPending}
              >
                {startedAt === undefined
                  ? "N/A"
                  : formatUptime(metrics.dataUpdatedAt / 1000 - startedAt)}
              </SystemItem>
              <SystemItem
                label="Process Memory"
                hint="RAM used by the SMSC process (resident set size): what the operating system and a container memory limit count."
                loading={metrics.isPending}
              >
                {memory === undefined ? "N/A" : formatBytes(memory)}
              </SystemItem>
              <SystemItem
                label="Database Size"
                hint="Size of the database on disk, its write-ahead log included."
                loading={metrics.isPending}
              >
                {database === undefined ? "N/A" : formatBytes(database)}
              </SystemItem>
              <SystemItem
                label="Single Sign-On"
                hint="Whether users can log in with your identity provider over OpenID Connect."
                loading={sso.isPending}
              >
                {!sso.data
                  ? "N/A"
                  : !sso.data.enabled
                    ? "Off"
                    : sso.data.display_name
                      ? `On · ${sso.data.display_name}`
                      : "On"}
              </SystemItem>
            </Grid>
          </Card>
        </Grid>
      </Section>
    </Box>
  );
}
