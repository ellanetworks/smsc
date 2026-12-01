import { useState } from "react";
import { Alert, TextField } from "@mui/material";
import { useMutation } from "@tanstack/react-query";
import EditDialog from "@/components/EditDialog";
import { useSnackbar } from "@/contexts/SnackbarContext";

export const MIN_RETENTION_DAYS = 1;
export const MAX_RETENTION_DAYS = 3650;

export default function RetentionDialog({
  title,
  description,
  itemLabel,
  failure,
  initialDays,
  onUpdate,
  onClose,
}: {
  title: string;
  description: string;
  itemLabel: string;
  failure: string;
  initialDays: number;
  onUpdate: (days: number) => Promise<unknown>;
  onClose: () => void;
}) {
  const { showSnackbar } = useSnackbar();
  const [value, setValue] = useState(String(initialDays));

  const mutation = useMutation({
    mutationFn: onUpdate,
    onSuccess: () => {
      showSnackbar("Retention updated successfully.", "success");
      onClose();
    },
  });

  const days = Number(value);
  const problem = !/^[0-9]+$/.test(value)
    ? "Days must be a whole number"
    : days < MIN_RETENTION_DAYS
      ? `Minimum retention is ${MIN_RETENTION_DAYS} day`
      : days > MAX_RETENTION_DAYS
        ? `Maximum retention is ${MAX_RETENTION_DAYS} days (10 years)`
        : undefined;
  const reduction = problem === undefined && days < initialDays;

  return (
    <EditDialog
      title={title}
      description={description}
      fullWidth={false}
      valid={problem === undefined}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() => mutation.mutate(days)}
      onClose={onClose}
      failure={failure}
    >
      {reduction && (
        <Alert severity="warning">
          Reducing retention from {initialDays} to {days} days will permanently
          delete {itemLabel} older than {days} day{days === 1 ? "" : "s"}.
        </Alert>
      )}
      <TextField
        label="Days"
        type="number"
        value={value}
        onChange={(e) => setValue(e.target.value)}
        error={problem !== undefined}
        helperText={
          problem ?? `${MIN_RETENTION_DAYS} to ${MAX_RETENTION_DAYS} days`
        }
        slotProps={{
          htmlInput: {
            min: MIN_RETENTION_DAYS,
            max: MAX_RETENTION_DAYS,
            step: 1,
          },
        }}
        autoFocus
        required
      />
    </EditDialog>
  );
}
