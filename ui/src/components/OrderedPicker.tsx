import { useState } from "react";
import {
  FormHelperText,
  FormLabel,
  IconButton,
  List,
  ListItem,
  ListItemButton,
  ListItemIcon,
  ListItemText,
  Menu,
  MenuItem,
  Stack,
} from "@mui/material";
import {
  Add as AddIcon,
  ArrowDownward as ArrowDownwardIcon,
  ArrowUpward as ArrowUpwardIcon,
  Delete as DeleteIcon,
} from "@mui/icons-material";
import { TABLE_CONTAINER_SX } from "@/utils/layout";

const ROW_HEIGHT = 44;
const VISIBLE_ROWS = 4;

const move = (ids: string[], from: number, to: number): string[] => {
  const next = [...ids];
  [next[from], next[to]] = [next[to], next[from]];
  return next;
};

export interface PickerItem {
  id: string;
  name: string;
}

export default function OrderedPicker({
  id,
  label,
  itemLabel,
  items,
  selected,
  onChange,
  required = false,
  hideLabel = false,
  max,
  helperText,
}: {
  id: string;
  label: string;
  itemLabel: string;
  items: PickerItem[];
  selected: string[];
  onChange: (ids: string[]) => void;
  required?: boolean;
  hideLabel?: boolean;
  max?: number;
  helperText?: string;
}) {
  const [menu, setMenu] = useState<HTMLElement | null>(null);
  const nameOf = (i: string) => items.find((x) => x.id === i)?.name ?? i;
  const available = items.filter((i) => !selected.includes(i.id));
  const full = max !== undefined && selected.length >= max;

  return (
    <Stack spacing={1}>
      {!hideLabel && (
        <FormLabel id={id} required={required}>
          {label}
        </FormLabel>
      )}
      <List
        dense
        disablePadding
        aria-labelledby={hideLabel ? undefined : id}
        aria-label={hideLabel ? label : undefined}
        sx={{
          ...TABLE_CONTAINER_SX,
          height: ROW_HEIGHT * VISIBLE_ROWS + 2,
          overflowY: "auto",
          "& .MuiListItem-root, & .MuiListItemButton-root": {
            minHeight: ROW_HEIGHT,
          },
        }}
      >
        {selected.map((t, index) => (
          <ListItem
            key={t}
            divider
            secondaryAction={
              <>
                <IconButton
                  size="small"
                  aria-label={`Move ${nameOf(t)} up`}
                  disabled={index === 0}
                  onClick={() => onChange(move(selected, index, index - 1))}
                >
                  <ArrowUpwardIcon fontSize="small" />
                </IconButton>
                <IconButton
                  size="small"
                  aria-label={`Move ${nameOf(t)} down`}
                  disabled={index === selected.length - 1}
                  onClick={() => onChange(move(selected, index, index + 1))}
                >
                  <ArrowDownwardIcon fontSize="small" />
                </IconButton>
                <IconButton
                  size="small"
                  aria-label={`Remove ${nameOf(t)}`}
                  onClick={() => onChange(selected.filter((i) => i !== t))}
                >
                  <DeleteIcon fontSize="small" />
                </IconButton>
              </>
            }
          >
            <ListItemText primary={`${index + 1}. ${nameOf(t)}`} />
          </ListItem>
        ))}
        <ListItemButton
          disabled={available.length === 0 || full}
          onClick={(e) => setMenu(e.currentTarget)}
          aria-haspopup="menu"
        >
          <ListItemIcon sx={{ minWidth: 32 }}>
            <AddIcon fontSize="small" color="primary" />
          </ListItemIcon>
          <ListItemText
            primary={
              full
                ? `At most ${max}`
                : available.length === 0
                  ? "All added"
                  : `Add ${itemLabel}`
            }
            slotProps={{ primary: { color: "primary" } }}
          />
        </ListItemButton>
      </List>
      <Menu anchorEl={menu} open={menu !== null} onClose={() => setMenu(null)}>
        {available.map((i) => (
          <MenuItem
            key={i.id}
            onClick={() => {
              onChange([...selected, i.id]);
              setMenu(null);
            }}
          >
            {i.name}
          </MenuItem>
        ))}
      </Menu>
      {helperText && <FormHelperText>{helperText}</FormHelperText>}
    </Stack>
  );
}
