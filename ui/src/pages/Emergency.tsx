import { useMemo, useState } from "react";
import {
  Box,
  Button,
  Chip,
  IconButton,
  MenuItem,
  Skeleton,
  Stack,
  Tab,
  Tabs,
  TextField,
  Tooltip,
  Typography,
} from "@mui/material";
import {
  Add as AddIcon,
  Delete as DeleteIcon,
  Download as DownloadIcon,
  Edit as EditIcon,
  PauseCircle as SuspendIcon,
  PlayCircle as ResumeIcon,
} from "@mui/icons-material";
import { DataGrid, type GridColDef } from "@mui/x-data-grid";
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import ConfirmDialog from "@/components/ConfirmDialog";
import { ServiceStatusChip } from "@/components/chips";
import EmergencyServiceDialog from "@/components/EmergencyServiceDialog";
import PageHeader from "@/components/PageHeader";
import QueryAlert from "@/components/QueryAlert";
import TimeRangePicker, {
  AUDIT_RANGES,
  EMPTY_TIME_RANGE,
  timeRangeFilter,
  timeRangeParams,
  type TimeRangeValue,
} from "@/components/TimeRangePicker";
import { useAuth } from "@/contexts/AuthContext";
import { errorMessage, useSnackbar } from "@/contexts/SnackbarContext";
import {
  deleteEmergencyService,
  EMERGENCY_OUTCOMES,
  type EmergencyOutcome,
  type EmergencyService,
  type EmergencyText,
  type EmergencyTextFilter,
  exportEmergencyTexts,
  listEmergencyServices,
  listEmergencyTexts,
  reasonLabels,
  resumeEmergencyService,
  suspendEmergencyService,
} from "@/queries/emergency";
import { formatTimestamp } from "@/utils/dates";
import { isE164 } from "@/utils/e164";
import { capitalized } from "@/utils/labels";
import { GRID_SX } from "@/utils/layout";

export const EMERGENCY_REFRESH_MS = 5000;

const MAX_SUSPEND_REASON = 200;

const outcomeColors: Record<
  EmergencyOutcome,
  "info" | "success" | "warning" | "error"
> = {
  pending: "info",
  delivered: "success",
  bounced: "warning",
  failed: "error",
};

const serviceColumns = (
  editable: boolean,
  suspendable: boolean,
  onEdit: (s: EmergencyService) => void,
  onDelete: (s: EmergencyService) => void,
  onSuspend: (s: EmergencyService) => void,
  onResume: (s: EmergencyService) => void,
): GridColDef<EmergencyService>[] => [
  {
    field: "name",
    headerName: "Name",
    flex: 0.8,
    minWidth: 140,
    renderCell: ({ row }) => (
      <Stack direction="row" spacing={1} sx={{ alignItems: "center" }}>
        <span>{row.name}</span>
        {row.aml && <Chip label="AML" size="small" variant="outlined" />}
      </Stack>
    ),
  },
  {
    field: "numbers",
    headerName: "Numbers",
    flex: 0.5,
    minWidth: 100,
    valueGetter: (_value, row) => row.numbers.join(", "),
  },
  {
    field: "esmes",
    headerName: "ESMEs",
    flex: 1,
    minWidth: 180,
    renderCell: ({ row }) =>
      row.esmes.length === 0 ? (
        "None"
      ) : (
        <Stack
          direction="row"
          spacing={0.5}
          useFlexGap
          sx={{ flexWrap: "nowrap", overflow: "hidden" }}
        >
          {row.esmes.map((t) => (
            <Tooltip
              key={t.system_id}
              title={t.bound ? "Bound as a receiver" : "Not bound"}
              arrow
            >
              <Chip
                label={t.system_id}
                size="small"
                color={t.bound ? "success" : "default"}
                variant={t.bound ? "filled" : "outlined"}
              />
            </Tooltip>
          ))}
        </Stack>
      ),
  },
  {
    field: "deadline_seconds",
    headerName: "Deadline",
    width: 100,
    valueGetter: (_value, row) => `${row.deadline_seconds} s`,
  },
  {
    field: "bounce_back",
    headerName: "Bounce-Back",
    flex: 1.4,
    minWidth: 220,
    renderCell: ({ row }) =>
      row.bounce_back.enabled ? (
        <Tooltip
          title={`From ${row.bounce_back.sender}: ${row.bounce_back.text}`}
          arrow
        >
          <Typography variant="body2" noWrap sx={{ minWidth: 0 }}>
            {row.bounce_back.text}
          </Typography>
        </Tooltip>
      ) : (
        "Off"
      ),
  },
  {
    field: "status",
    headerName: "Status",
    minWidth: 170,
    renderCell: ({ row }) =>
      row.suspension ? (
        <Tooltip
          title={`${row.suspension.reason} · by ${row.suspension.by} · ${formatTimestamp(row.suspension.at)}`}
          arrow
        >
          <span>
            <ServiceStatusChip service={row} />
          </span>
        </Tooltip>
      ) : (
        <ServiceStatusChip service={row} />
      ),
  },
  ...(editable || suspendable
    ? [
        {
          field: "actions",
          headerName: "Actions",
          width: 130,
          align: "right",
          headerAlign: "right",
          renderCell: ({ row }) => (
            <>
              {suspendable &&
                (row.suspension ? (
                  <Tooltip title="Resume" arrow>
                    <IconButton
                      size="small"
                      aria-label={`Resume ${row.name}`}
                      onClick={() => onResume(row)}
                    >
                      <ResumeIcon fontSize="small" color="primary" />
                    </IconButton>
                  </Tooltip>
                ) : (
                  <Tooltip title="Suspend" arrow>
                    <IconButton
                      size="small"
                      aria-label={`Suspend ${row.name}`}
                      onClick={() => onSuspend(row)}
                    >
                      <SuspendIcon fontSize="small" color="primary" />
                    </IconButton>
                  </Tooltip>
                ))}
              {editable && (
                <>
                  <Tooltip title="Edit" arrow>
                    <IconButton
                      size="small"
                      aria-label={`Edit ${row.name}`}
                      onClick={() => onEdit(row)}
                    >
                      <EditIcon fontSize="small" color="primary" />
                    </IconButton>
                  </Tooltip>
                  <Tooltip title="Delete" arrow>
                    <IconButton
                      size="small"
                      aria-label={`Delete ${row.name}`}
                      onClick={() => onDelete(row)}
                    >
                      <DeleteIcon fontSize="small" color="primary" />
                    </IconButton>
                  </Tooltip>
                </>
              )}
            </>
          ),
        } satisfies GridColDef<EmergencyService>,
      ]
    : []),
];

function SuspendDialog({
  service,
  onClose,
}: {
  service: EmergencyService;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [reason, setReason] = useState("");
  const trimmed = reason.trim();
  const valid = trimmed.length > 0 && trimmed.length <= MAX_SUSPEND_REASON;

  const suspend = useMutation({
    mutationFn: () => suspendEmergencyService(service.name, trimmed),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["emergency"] });
      showSnackbar(`${service.name} suspended.`, "success");
      onClose();
    },
  });

  return (
    <ConfirmDialog
      title="Suspend Emergency Service"
      description={`While ${service.name} is suspended, every text to ${service.numbers.join(", ")} is bounced back instead of delivered.`}
      confirmLabel="Suspend"
      pendingLabel="Suspending…"
      confirmDisabled={!valid}
      pending={suspend.isPending}
      onConfirm={() => suspend.mutate()}
      onClose={onClose}
      maxWidth="sm"
    >
      <Stack spacing={2} sx={{ mt: 2 }}>
        <TextField
          label="Reason"
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          helperText={`Such as the PSAP's request. 1 to ${MAX_SUSPEND_REASON} characters.`}
          error={trimmed.length > MAX_SUSPEND_REASON}
          required
          autoFocus
        />
        {suspend.error && (
          <Typography variant="body2" color="error" role="alert">
            Could not suspend: {errorMessage(suspend.error)}
          </Typography>
        )}
      </Stack>
    </ConfirmDialog>
  );
}

function Services() {
  const auth = useAuth();
  const editable = auth.can("emergency:update");
  const suspendable = auth.can("emergency:suspend");
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [editing, setEditing] = useState<EmergencyService | "new" | null>(null);
  const [deleting, setDeleting] = useState<EmergencyService | null>(null);
  const [suspending, setSuspending] = useState<EmergencyService | null>(null);
  const [resuming, setResuming] = useState<EmergencyService | null>(null);

  const services = useQuery({
    queryKey: ["emergency", "services"],
    queryFn: listEmergencyServices,
    refetchInterval: EMERGENCY_REFRESH_MS,
  });

  const remove = useMutation({
    mutationFn: (s: EmergencyService) => deleteEmergencyService(s.name),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["emergency"] });
      void queryClient.invalidateQueries({ queryKey: ["esmes"] });
      showSnackbar("Emergency service deleted successfully.", "success");
      setDeleting(null);
    },
    onError: (error) => {
      setDeleting(null);
      showSnackbar(
        `Failed to delete the emergency service: ${errorMessage(error)}`,
        "error",
      );
    },
  });

  const resume = useMutation({
    mutationFn: (s: EmergencyService) => resumeEmergencyService(s.name),
    onSuccess: (_data, s) => {
      void queryClient.invalidateQueries({ queryKey: ["emergency"] });
      showSnackbar(`${s.name} resumed.`, "success");
      setResuming(null);
    },
    onError: (error) => {
      setResuming(null);
      showSnackbar(`Failed to resume: ${errorMessage(error)}`, "error");
    },
  });

  return (
    <>
      <Stack
        direction="row"
        sx={{
          mb: 2,
          alignItems: "center",
          justifyContent: "space-between",
          gap: 2,
        }}
      >
        <Box>
          <Typography id="emergency-services-title" variant="h6" component="h2">
            {services.data
              ? `Emergency Services (${services.data.length})`
              : "Emergency Services"}
          </Typography>
          <Typography variant="body2" color="text.secondary">
            Each service answers texts sent to its emergency numbers.
          </Typography>
        </Box>
        {editable && (
          <Stack direction="row" spacing={2} sx={{ flexShrink: 0 }}>
            <Button
              variant="contained"
              color="success"
              startIcon={<AddIcon />}
              onClick={() => setEditing("new")}
            >
              Add Service
            </Button>
          </Stack>
        )}
      </Stack>
      <QueryAlert query={services} subject="emergency services" />
      {services.isPending && <Skeleton variant="rounded" height={120} />}
      {services.data && (
        <DataGrid<EmergencyService>
          aria-label="Emergency services"
          rows={services.data}
          columns={serviceColumns(
            editable,
            suspendable,
            setEditing,
            setDeleting,
            setSuspending,
            setResuming,
          )}
          getRowId={(s) => s.name}
          disableColumnSorting
          disableColumnFilter
          disableColumnMenu
          disableRowSelectionOnClick
          disableVirtualization
          hideFooter
          localeText={{
            noRowsLabel:
              "No emergency services. Texts to emergency numbers are handled as any other text.",
          }}
          autoHeight
          sx={{
            ...GRID_SX,
            "& .MuiDataGrid-cell": {
              ...GRID_SX["& .MuiDataGrid-cell"],
              display: "flex",
              alignItems: "center",
            },
          }}
        />
      )}
      {editing !== null && (
        <EmergencyServiceDialog
          service={editing === "new" ? undefined : editing}
          onClose={() => setEditing(null)}
        />
      )}
      {suspending && (
        <SuspendDialog
          service={suspending}
          onClose={() => setSuspending(null)}
        />
      )}
      {resuming && (
        <ConfirmDialog
          title="Resume Emergency Service"
          description={`Deliver texts to ${resuming.numbers.join(", ")} to ${resuming.name}'s ESMEs again?`}
          confirmLabel="Resume"
          confirmColor="success"
          pending={resume.isPending}
          onConfirm={() => resume.mutate(resuming)}
          onClose={() => setResuming(null)}
        />
      )}
      {deleting && (
        <ConfirmDialog
          title="Delete Emergency Service"
          description={`Delete ${deleting.name}? Texts to ${deleting.numbers.join(", ")} are then handled as any other text, and are not bounced back. Its records stay.`}
          confirmLabel="Delete"
          pending={remove.isPending}
          onConfirm={() => remove.mutate(deleting)}
          onClose={() => setDeleting(null)}
        />
      )}
    </>
  );
}

const textColumns: GridColDef<EmergencyText>[] = [
  {
    field: "received_at",
    headerName: "Received",
    flex: 1,
    minWidth: 170,
    valueGetter: (_value, row) => formatTimestamp(row.received_at),
  },
  {
    field: "service",
    headerName: "Service",
    flex: 0.8,
    minWidth: 130,
    renderCell: ({ row }) => (
      <Stack direction="row" spacing={1} sx={{ alignItems: "center" }}>
        <span>{row.service}</span>
        {row.aml && <Chip label="AML" size="small" variant="outlined" />}
      </Stack>
    ),
  },
  { field: "from", headerName: "From", flex: 0.8, minWidth: 140 },
  {
    field: "imsi",
    headerName: "IMSI",
    flex: 0.8,
    minWidth: 150,
    valueGetter: (_value, row) => row.imsi || "—",
  },
  { field: "number", headerName: "To", width: 80 },
  {
    field: "outcome",
    headerName: "Outcome",
    width: 120,
    renderCell: ({ row }) => (
      <Chip
        label={capitalized(row.outcome)}
        color={outcomeColors[row.outcome] ?? "default"}
        size="small"
      />
    ),
  },
  {
    field: "reason",
    headerName: "Reason",
    width: 120,
    valueGetter: (_value, row) =>
      row.reason ? (reasonLabels[row.reason] ?? row.reason) : "—",
  },
  {
    field: "esme",
    headerName: "ESME",
    flex: 0.6,
    minWidth: 110,
    valueGetter: (_value, row) => row.esme || "—",
  },
  { field: "failovers", headerName: "Failovers", width: 100 },
  {
    field: "message_id",
    headerName: "Message",
    width: 100,
  },
];

function Records() {
  const { showSnackbar } = useSnackbar();
  const [service, setService] = useState("");
  const [outcome, setOutcome] = useState("");
  const [from, setFrom] = useState("");
  const [range, setRange] = useState<TimeRangeValue>(EMPTY_TIME_RANGE);
  const [exporting, setExporting] = useState(false);

  const services = useQuery({
    queryKey: ["emergency", "services"],
    queryFn: listEmergencyServices,
  });

  const fromE164 = from === "" ? "" : from.startsWith("+") ? from : `+${from}`;
  const fromValid = from === "" || isE164(fromE164);

  const filter: EmergencyTextFilter = useMemo(
    () => ({
      service,
      outcome,
      from: fromValid ? fromE164 : "",
      ...timeRangeParams(timeRangeFilter(range), { ranges: AUDIT_RANGES }),
    }),
    [service, outcome, fromValid, fromE164, range],
  );

  const texts = useInfiniteQuery({
    queryKey: ["emergency", "texts", filter],
    queryFn: ({ pageParam }) => listEmergencyTexts(filter, pageParam),
    initialPageParam: undefined as number | undefined,
    getNextPageParam: (last) => last.next_before,
  });

  const rows = texts.data?.pages.flatMap((p) => p.items) ?? [];

  const download = async () => {
    setExporting(true);
    try {
      const blob = await exportEmergencyTexts(filter);
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = "emergency_texts.csv";
      link.click();
      URL.revokeObjectURL(url);
    } catch (error) {
      showSnackbar(`Failed to export: ${errorMessage(error)}`, "error");
    } finally {
      setExporting(false);
    }
  };

  return (
    <>
      <Stack
        direction={{ xs: "column", sm: "row" }}
        spacing={2}
        useFlexGap
        sx={{ mb: 2, flexWrap: "wrap" }}
      >
        <TimeRangePicker
          value={range}
          onChange={setRange}
          ranges={AUDIT_RANGES}
        />
        <TextField
          select
          label="Service"
          size="small"
          value={service}
          onChange={(e) => setService(e.target.value)}
          sx={{ minWidth: 160 }}
        >
          <MenuItem value="">All</MenuItem>
          {(services.data ?? []).map((s) => (
            <MenuItem key={s.name} value={s.name}>
              {s.name}
            </MenuItem>
          ))}
        </TextField>
        <TextField
          select
          label="Outcome"
          size="small"
          value={outcome}
          onChange={(e) => setOutcome(e.target.value)}
          sx={{ minWidth: 140 }}
        >
          <MenuItem value="">All</MenuItem>
          {EMERGENCY_OUTCOMES.map((o) => (
            <MenuItem key={o} value={o}>
              {capitalized(o)}
            </MenuItem>
          ))}
        </TextField>
        <TextField
          label="From"
          size="small"
          value={from}
          onChange={(e) => setFrom(e.target.value.trim())}
          error={!fromValid}
          helperText={fromValid ? undefined : "An E.164 number."}
          placeholder="+15551230001"
        />
        <Button
          variant="outlined"
          startIcon={<DownloadIcon />}
          onClick={() => void download()}
          disabled={exporting}
          sx={{ ml: { sm: "auto" } }}
        >
          {exporting ? "Exporting…" : "Export CSV"}
        </Button>
      </Stack>
      <QueryAlert query={texts} subject="emergency text records" />
      <DataGrid<EmergencyText>
        aria-label="Emergency text records"
        density="compact"
        rows={rows}
        columns={textColumns}
        loading={texts.isPending}
        disableColumnSorting
        disableColumnFilter
        disableColumnMenu
        disableRowSelectionOnClick
        disableVirtualization
        hideFooter
        localeText={{ noRowsLabel: "No emergency texts." }}
        autoHeight
        sx={GRID_SX}
      />
      {texts.hasNextPage && (
        <Box sx={{ mt: 2, textAlign: "center" }}>
          <Button
            onClick={() => void texts.fetchNextPage()}
            disabled={texts.isFetchingNextPage}
          >
            {texts.isFetchingNextPage ? "Loading…" : "Load More"}
          </Button>
        </Box>
      )}
    </>
  );
}

export default function Emergency() {
  const auth = useAuth();
  const records = auth.can("emergency:records");
  const [tab, setTab] = useState<"services" | "records">("services");

  return (
    <Box component="section" aria-labelledby="emergency-title">
      <PageHeader
        id="emergency-title"
        title="Emergency"
        description="Route texts to emergency numbers, such as 911, to the services that answer them."
      />
      {records && (
        <Tabs
          value={tab}
          onChange={(_e, value: "services" | "records") => setTab(value)}
          sx={{ mb: 2 }}
        >
          <Tab value="services" label="Services" />
          <Tab value="records" label="Records" />
        </Tabs>
      )}
      {tab === "services" || !records ? <Services /> : <Records />}
    </Box>
  );
}
