import { useQueryClient } from "@tanstack/react-query";
import RetentionDialog from "@/components/RetentionDialog";
import { type RetentionSettings, updateRetention } from "@/queries/retention";

export default function EditRetentionDialog({
  retention,
  onClose,
}: {
  retention: RetentionSettings;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();

  return (
    <RetentionDialog
      title="Edit Message Retention Policy"
      description="Set the number of days to retain finished messages. After this period, messages will be automatically deleted."
      itemLabel="finished messages"
      failure="Failed to update message retention policy"
      initialDays={retention.days}
      onUpdate={(days) =>
        updateRetention({ days }).then((updated) =>
          queryClient.setQueryData(["retention"], updated),
        )
      }
      onClose={onClose}
    />
  );
}
