import { useState, type ReactNode } from "react";
import {
  Box,
  FormControlLabel,
  MenuItem,
  Switch,
  TextField,
  Typography,
} from "@mui/material";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import EditDialog from "@/components/EditDialog";
import { useSnackbar } from "@/contexts/SnackbarContext";
import {
  createEmergencyService,
  type EmergencyService,
  type EmergencyServiceParams,
  MAX_NUMBERS,
  MAX_ESMES,
  updateEmergencyService,
} from "@/queries/emergency";
import { listESMEs } from "@/queries/smpp";
import { singleMessage } from "@/utils/sms";

const NAME = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const NUMBER = /^[0-9]{1,20}$/;

export const splitNumbers = (s: string): string[] =>
  s
    .split(/[\s,]+/)
    .map((n) => n.trim())
    .filter(Boolean);

export const numbersError = (numbers: string[]): string | undefined => {
  if (numbers.length === 0 || numbers.length > MAX_NUMBERS) {
    return `1 to ${MAX_NUMBERS} numbers.`;
  }
  const bad = numbers.find((n) => !NUMBER.test(n));
  if (bad !== undefined) return `${bad} must be 1 to 20 digits.`;
  if (new Set(numbers).size !== numbers.length) {
    return "A number appears twice.";
  }
  return undefined;
};

const encodingLabels = { gsm7: "GSM 7-bit", ucs2: "UCS-2" } as const;

function Section({
  title,
  description,
  children,
}: {
  title: string;
  description: string;
  children: ReactNode;
}) {
  return (
    <Box
      component="section"
      sx={{ display: "flex", flexDirection: "column", gap: 2 }}
    >
      <Box>
        <Typography variant="subtitle2">{title}</Typography>
        <Typography variant="body2" color="text.secondary">
          {description}
        </Typography>
      </Box>
      {children}
    </Box>
  );
}

export default function EmergencyServiceDialog({
  service,
  initial,
  onClose,
}: {
  service?: EmergencyService;
  initial?: EmergencyServiceParams;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const allESMEs = useQuery({ queryKey: ["esmes"], queryFn: listESMEs });
  const start = service
    ? {
        ...service,
        esmes: service.esmes.map((t) => t.system_id),
      }
    : initial;

  const [name, setName] = useState(start?.name ?? "");
  const [numbers, setNumbers] = useState((start?.numbers ?? []).join(", "));
  const [selected, setSelected] = useState<string[]>(start?.esmes ?? []);
  const [aml, setAML] = useState(start?.aml ?? false);
  const [text, setText] = useState(start?.bounce_back ?? "");

  const numberList = splitNumbers(numbers);
  const params = (): EmergencyServiceParams => ({
    name,
    aml,
    numbers: numberList,
    esmes: selected,
    bounce_back: aml ? null : text,
  });

  const mutation = useMutation({
    mutationFn: () =>
      service
        ? updateEmergencyService(service.name, params())
        : createEmergencyService(params()),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["emergency"] });
      void queryClient.invalidateQueries({ queryKey: ["esmes"] });
      showSnackbar(
        service
          ? "Emergency service updated successfully."
          : "Emergency service added successfully.",
        "success",
      );
      onClose();
    },
  });

  const nameProblem =
    service || name === "" || NAME.test(name)
      ? undefined
      : "1 to 63 lowercase letters, digits and inner hyphens.";
  const numbersProblem = numbers === "" ? undefined : numbersError(numberList);
  const message = singleMessage(text);
  const textProblem = aml
    ? undefined
    : text === ""
      ? "The text the sender receives."
      : message.fits
        ? undefined
        : `Too long for one short message: ${message.used} of ${message.limit} ${encodingLabels[message.encoding]} characters.`;
  const bouncing = !aml;
  const missingNumber =
    !aml &&
    text !== "" &&
    numberList.length > 0 &&
    !numberList.some((n) => text.includes(n));

  const valid =
    NAME.test(name) &&
    numbersError(numberList) === undefined &&
    selected.length <= MAX_ESMES &&
    (aml || (text !== "" && message.fits));

  return (
    <EditDialog
      title={service ? "Edit Emergency Service" : "Add Emergency Service"}
      valid={valid}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() => mutation.mutate()}
      onClose={onClose}
      submitLabel={service ? "Update" : "Add"}
      pendingLabel={service ? "Updating…" : "Adding…"}
      failure={
        service
          ? "Could not update the emergency service"
          : "Could not add the emergency service"
      }
    >
      <Section
        title="Service"
        description="The numbers phones text, and the kind of texts the service takes."
      >
        <TextField
          label="Name"
          value={name}
          onChange={(e) => setName(e.target.value)}
          error={nameProblem !== undefined}
          helperText={nameProblem ?? (service ? " " : "Such as text-to-911.")}
          disabled={service !== undefined}
          required={!service}
          autoFocus={!service}
          autoComplete="off"
        />
        <TextField
          label="Numbers"
          value={numbers}
          onChange={(e) => setNumbers(e.target.value)}
          error={numbersProblem !== undefined}
          helperText={
            numbersProblem ??
            "As dialled, separated by commas. Such as 999, 112."
          }
          required
          autoComplete="off"
        />
        <FormControlLabel
          control={
            <Switch checked={aml} onChange={(e) => setAML(e.target.checked)} />
          }
          label="AML: takes Advanced Mobile Location messages"
        />
      </Section>
      <Section
        title="ESMEs"
        description="The ESMEs that receive the texts, tried in the order picked."
      >
        <TextField
          select
          label="ESMEs"
          value={selected}
          onChange={(e) => {
            const value = e.target.value as unknown as string[] | string;
            setSelected(typeof value === "string" ? value.split(",") : value);
          }}
          error={selected.length > MAX_ESMES}
          helperText={
            selected.length > MAX_ESMES
              ? `At most ${MAX_ESMES} ESMEs.`
              : "Without one, no text is delivered."
          }
          slotProps={{
            select: {
              multiple: true,
              renderValue: (value) => (value as string[]).join(", "),
            },
          }}
        >
          {(allESMEs.data ?? []).map((e) => (
            <MenuItem key={e.system_id} value={e.system_id}>
              {selected.includes(e.system_id)
                ? `${selected.indexOf(e.system_id) + 1}. ${e.system_id}`
                : e.system_id}
            </MenuItem>
          ))}
        </TextField>
      </Section>
      <Section
        title="Bounce-Back"
        description={
          aml
            ? "AML messages are never bounced back: the caller never sees them."
            : "The reply the sender gets, from the number they texted, when no ESME takes the text."
        }
      >
        <TextField
          label="Bounce-back text"
          value={text}
          onChange={(e) => setText(e.target.value)}
          disabled={!bouncing}
          error={bouncing && textProblem !== undefined && text !== ""}
          helperText={
            !bouncing
              ? " "
              : (textProblem ??
                (missingNumber
                  ? "The text names none of the service's numbers."
                  : `${encodingLabels[message.encoding]} · ${message.used} of ${message.limit} characters`))
          }
          multiline
          minRows={2}
          required={bouncing}
        />
      </Section>
    </EditDialog>
  );
}
