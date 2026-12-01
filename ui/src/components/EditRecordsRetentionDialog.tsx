import { useQueryClient } from "@tanstack/react-query";
import RetentionDialog from "@/components/RetentionDialog";
import { type RetentionSettings, updateRetention } from "@/queries/retention";

export default function EditRecordsRetentionDialog({
  retention,
  onClose,
}: {
  retention: RetentionSettings;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();

  return (
    <RetentionDialog
      title="Edit Emergency Record Retention Policy"
      description="Set the number of days to retain emergency text records. After this period, records will be automatically deleted."
      itemLabel="emergency text records"
      failure="Failed to update emergency record retention policy"
      initialDays={retention.emergency_records_days ?? 730}
      onUpdate={(days) =>
        updateRetention({
          days: retention.days,
          emergency_records_days: days,
        }).then((updated) => queryClient.setQueryData(["retention"], updated))
      }
      onClose={onClose}
    />
  );
}
