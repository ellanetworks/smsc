import { useState } from "react";
import {
  Alert,
  FormControlLabel,
  MenuItem,
  Switch,
  TextField,
} from "@mui/material";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import EditDialog from "@/components/EditDialog";
import { useSnackbar } from "@/contexts/SnackbarContext";
import {
  createEmergencyService,
  DEFAULT_DEADLINE_SECONDS,
  type EmergencyService,
  type EmergencyServiceParams,
  MAX_DEADLINE_SECONDS,
  MAX_NUMBERS,
  MAX_ESMES,
  MIN_DEADLINE_SECONDS,
  updateEmergencyService,
} from "@/queries/emergency";
import { listESMEs } from "@/queries/smpp";
import { isOriginatorName } from "@/utils/originator";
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

export const senderError = (sender: string): string | undefined =>
  NUMBER.test(sender) || isOriginatorName(sender)
    ? undefined
    : "1 to 20 digits, or a name of 1 to 11 letters and digits.";

const encodingLabels = { gsm7: "GSM 7-bit", ucs2: "UCS-2" } as const;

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
  const [deadline, setDeadline] = useState(
    String(start?.deadline_seconds ?? DEFAULT_DEADLINE_SECONDS),
  );
  const [aml, setAML] = useState(start?.aml ?? false);
  const [enabled, setEnabled] = useState(start?.bounce_back.enabled ?? true);
  const [text, setText] = useState(start?.bounce_back.text ?? "");
  const [sender, setSender] = useState(start?.bounce_back.sender ?? "");

  const numberList = splitNumbers(numbers);
  const params = (): EmergencyServiceParams => ({
    name,
    aml,
    numbers: numberList,
    esmes: selected,
    deadline_seconds: Number(deadline),
    bounce_back:
      enabled && !aml
        ? { enabled, text, sender }
        : { enabled: false, text: "", sender: "" },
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
  const deadlineValid =
    /^[0-9]{1,3}$/.test(deadline) &&
    Number(deadline) >= MIN_DEADLINE_SECONDS &&
    Number(deadline) <= MAX_DEADLINE_SECONDS;
  const message = singleMessage(text);
  const textProblem = !enabled
    ? undefined
    : text === ""
      ? "The text the sender receives."
      : message.fits
        ? undefined
        : `Too long for one short message: ${message.used} of ${message.limit} ${encodingLabels[message.encoding]} characters.`;
  const senderProblem =
    !enabled || sender === "" ? undefined : senderError(sender);
  const missingNumber =
    enabled &&
    text !== "" &&
    numberList.length > 0 &&
    !numberList.some((n) => text.includes(n));

  const valid =
    NAME.test(name) &&
    numbersError(numberList) === undefined &&
    selected.length <= MAX_ESMES &&
    deadlineValid &&
    (!enabled ||
      aml ||
      (text !== "" && message.fits && senderError(sender) === undefined));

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
      <TextField
        label="Name"
        value={name}
        onChange={(e) => setName(e.target.value)}
        error={nameProblem !== undefined}
        helperText={
          nameProblem ?? (service ? undefined : "Such as text-to-911.")
        }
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
          "The numbers phones text, as dialled, separated by commas. Such as 999, 112."
        }
        required
        autoComplete="off"
      />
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
            : "The ESMEs that receive the texts, tried in the order picked. Without one, every text is bounced back."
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
      <TextField
        label="Deadline (seconds)"
        type="number"
        value={deadline}
        onChange={(e) => setDeadline(e.target.value)}
        error={!deadlineValid}
        helperText={
          deadlineValid
            ? "A text no ESME acknowledges in this time is bounced back."
            : `${MIN_DEADLINE_SECONDS} to ${MAX_DEADLINE_SECONDS} seconds.`
        }
        slotProps={{
          htmlInput: {
            min: MIN_DEADLINE_SECONDS,
            max: MAX_DEADLINE_SECONDS,
            step: 1,
          },
        }}
        required
      />
      <FormControlLabel
        control={
          <Switch checked={aml} onChange={(e) => setAML(e.target.checked)} />
        }
        label="AML: takes Advanced Mobile Location messages, never bounced back"
      />
      {!aml && (
        <FormControlLabel
          control={
            <Switch
              checked={enabled}
              onChange={(e) => setEnabled(e.target.checked)}
            />
          }
          label="Bounce back texts that cannot be delivered"
        />
      )}
      {enabled && !aml && (
        <>
          <TextField
            label="Bounce-back text"
            value={text}
            onChange={(e) => setText(e.target.value)}
            error={textProblem !== undefined && text !== ""}
            helperText={
              textProblem ??
              `${encodingLabels[message.encoding]} · ${message.used} of ${message.limit} characters`
            }
            multiline
            minRows={2}
            required
          />
          <TextField
            label="Bounce-back sender"
            value={sender}
            onChange={(e) => setSender(e.target.value)}
            error={senderProblem !== undefined}
            helperText={senderProblem ?? "Such as 911."}
            required
            autoComplete="off"
          />
          {missingNumber && (
            <Alert severity="warning">
              The text names none of the service's numbers. Tell the sender
              another way to reach emergency services.
            </Alert>
          )}
        </>
      )}
    </EditDialog>
  );
}
