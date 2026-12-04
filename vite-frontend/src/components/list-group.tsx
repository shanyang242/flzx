import { useState } from "react";
import { ChevronDown } from "lucide-react";

import { getStoredValue, setStoredValue } from "@/utils/identity-storage";

const COLLAPSED_KEY = "flzx_list_group_collapsed";

function readStorage(key: string): string | null {
  try {
    return getStoredValue(localStorage, key);
  } catch {
    return null;
  }
}

function writeStorage(key: string, value: string) {
  try {
    setStoredValue(localStorage, key, value);
  } catch {
    // Remembering the layout is only a convenience.
  }
}

export interface Group<T> {
  key: string;
  title: string;
  items: T[];
}

/** Groups items by key, ordered by title so the layout stays stable. */
export function groupItems<T>(
  items: T[],
  keyOf: (item: T) => string,
  titleOf: (key: string, first: T) => string,
): Group<T>[] {
  const map = new Map<string, Group<T>>();

  for (const item of items) {
    const key = keyOf(item);
    let g = map.get(key);

    if (!g) {
      g = { key, title: titleOf(key, item), items: [] };
      map.set(key, g);
    }
    g.items.push(item);
  }

  return [...map.values()].sort((a, b) =>
    a.title.localeCompare(b.title, "zh-CN"),
  );
}

function readCollapsed(): Set<string> {
  try {
    const raw = readStorage(COLLAPSED_KEY);

    return new Set(raw ? (JSON.parse(raw) as string[]) : []);
  } catch {
    return new Set();
  }
}

/** Remembers which groups are folded, per section. */
export function useCollapsed(): [
  (id: string) => boolean,
  (id: string) => void,
  (ids: string[], fold: boolean) => void,
] {
  const [collapsed, setCollapsed] = useState<Set<string>>(readCollapsed);

  return [
    (id) => collapsed.has(id),
    (id) => {
      setCollapsed((prev) => {
        const next = new Set(prev);

        if (next.has(id)) next.delete(id);
        else next.add(id);
        writeStorage(COLLAPSED_KEY, JSON.stringify([...next]));

        return next;
      });
    },
    (ids, fold) => {
      setCollapsed((prev) => {
        const next = new Set(prev);

        for (const id of ids) {
          if (fold) next.add(id);
          else next.delete(id);
        }
        writeStorage(COLLAPSED_KEY, JSON.stringify([...next]));

        return next;
      });
    },
  ];
}

export function GroupHeader({
  title,
  count,
  unit,
  collapsed,
  extra,
  onToggle,
}: {
  title: string;
  count: number;
  unit: string;
  collapsed: boolean;
  extra?: React.ReactNode;
  onToggle: () => void;
}) {
  return (
    <button
      className="list-group-title flex w-full items-center gap-1.5 border-b border-divider px-2 pb-1.5 pt-5 text-left"
      type="button"
      onClick={onToggle}
    >
      <ChevronDown
        className={`h-3.5 w-3.5 shrink-0 text-default-400 transition-transform ${
          collapsed ? "-rotate-90" : ""
        }`}
      />
      <span className="truncate text-xs font-medium text-default-500">
        {title}
      </span>
      <span className="shrink-0 text-xs tabular-nums text-default-400">
        {count} {unit}
      </span>
      {extra && <span className="ml-auto flex shrink-0 gap-1">{extra}</span>}
    </button>
  );
}
