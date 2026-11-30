import { useState } from "react";
import { TextField } from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import EditDialog from "@/components/EditDialog";
import { useSnackbar } from "@/contexts/SnackbarContext";
import { type RetentionSettings, updateRetention } from "@/queries/retention";

export default function EditRetentionDialog({
  retention,
  onClose,
}: {
  retention: RetentionSettings;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [days, setDays] = useState(String(retention.days));
  const emergency = retention.emergency_records_days !== undefined;
  const [records, setRecords] = useState(
    String(retention.emergency_records_days ?? ""),
  );

  const mutation = useMutation({
    mutationFn: updateRetention,
    onSuccess: (updated) => {
      queryClient.setQueryData(["retention"], updated);
      showSnackbar("Retention updated successfully.", "success");
      onClose();
    },
  });

  const daysValid = /^[1-9][0-9]{0,5}$/.test(days);
  const recordsValid = !emergency || /^[1-9][0-9]{0,5}$/.test(records);
  const valid = daysValid && recordsValid;

  return (
    <EditDialog
      title="Edit Retention"
      valid={valid}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() =>
        mutation.mutate(
          emergency
            ? { days: Number(days), emergency_records_days: Number(records) }
            : { days: Number(days) },
        )
      }
      onClose={onClose}
    >
      <TextField
        label="Days"
        type="number"
        value={days}
        onChange={(e) => setDays(e.target.value)}
        error={!daysValid}
        helperText={
          daysValid
            ? "Finished messages older than this are deleted, with their status reports and delivery attempts."
            : "A whole number of days, at least 1."
        }
        slotProps={{ htmlInput: { min: 1, step: 1 } }}
        required
      />
      {emergency && (
        <TextField
          label="Emergency text records (days)"
          type="number"
          value={records}
          onChange={(e) => setRecords(e.target.value)}
          error={!recordsValid}
          helperText={
            recordsValid
              ? "Records of emergency texts older than this are deleted. They hold the sender and the outcome, not the text."
              : "A whole number of days, at least 1."
          }
          slotProps={{ htmlInput: { min: 1, step: 1 } }}
          required
        />
      )}
    </EditDialog>
  );
}
