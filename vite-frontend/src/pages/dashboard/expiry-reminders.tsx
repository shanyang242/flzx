import { Bell, ChevronRight } from "lucide-react";
import { useNavigate } from "react-router-dom";

import { invalidatePageCache } from "@/hooks/use-cached-state";
import { useI18n } from "@/i18n";
import { Button } from "@/shadcn-bridge/heroui/button";
import {
  Dropdown,
  DropdownItem,
  DropdownMenu,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownTrigger,
} from "@/shadcn-bridge/heroui/dropdown";

export interface ExpiryReminder {
  id: number;
  name: string;
  at: number;
  days: number;
}

export function ExpiryReminders({
  reminders,
}: {
  reminders: ExpiryReminder[];
}) {
  const { t, locale } = useI18n();
  const navigate = useNavigate();
  const count = reminders.length;
  const first = reminders[0]?.days;
  const badgeColor =
    first <= 0
      ? "bg-danger-700 text-white"
      : first <= 3
        ? "bg-warning-700 text-white"
        : "bg-foreground text-background";

  return (
    <Dropdown placement="bottom-end">
      <DropdownTrigger>
        <Button
          aria-label={t("到期提醒，{count} 台服务器", { count })}
          className="relative h-10 gap-1.5 rounded-lg data-[state=open]:bg-default-100 max-sm:w-10 max-sm:p-0 sm:h-9"
          size="sm"
          title={t("到期提醒")}
          variant="bordered"
        >
          <Bell className="size-4" />
          {count > 0 && (
            <span
              className={`inline-flex h-4 min-w-4 items-center justify-center rounded-full px-1 text-[0.6875rem] font-semibold tabular-nums max-sm:absolute max-sm:-right-1 max-sm:-top-1 ${badgeColor}`}
            >
              {count > 99 ? "99+" : count}
            </span>
          )}
        </Button>
      </DropdownTrigger>
      <DropdownMenu
        aria-label={t("到期提醒")}
        className="max-h-[min(26rem,var(--radix-dropdown-menu-content-available-height))] w-[calc(100vw-2rem)] overscroll-contain rounded-xl sm:w-[22rem]"
        collisionPadding={16}
      >
        <DropdownMenuLabel className="flex items-center justify-between gap-2 px-3 py-2 text-sm font-semibold">
          {t("到期提醒")}
          <span className="text-xs font-normal text-muted-data">
            {t("已到期及未来 30 天")}
          </span>
        </DropdownMenuLabel>
        <DropdownMenuSeparator />
        {count === 0 && (
          <p className="px-3 py-5 text-center text-sm text-muted-data">
            {t("暂无到期提醒")}
          </p>
        )}
        {reminders.map(({ id, name, at, days }) => (
          <DropdownItem
            key={id}
            closeOnSelect
            className="cursor-pointer px-3 py-2.5"
            onPress={() => {
              invalidatePageCache("node");
              navigate("/node", { state: { editNodeId: id } });
            }}
          >
            <span className="min-w-0 flex-1">
              <span className="block truncate font-medium" title={name}>
                {name}
              </span>
              <span className="block text-xs tabular-nums text-muted-data">
                {new Date(at).toLocaleDateString(locale, {
                  year: "numeric",
                  month: "long",
                  day: "numeric",
                })}
              </span>
            </span>
            <span
              className={`shrink-0 text-xs font-medium tabular-nums ${
                days <= 0
                  ? "text-danger-700 dark:text-danger-400"
                  : days <= 3
                    ? "text-warning-700 dark:text-warning"
                    : "text-default-700"
              }`}
            >
              {days <= 0 ? t("已到期") : t("剩 {days} 天", { days })}
            </span>
            <ChevronRight className="size-3.5 shrink-0 text-muted-data" />
          </DropdownItem>
        ))}
      </DropdownMenu>
    </Dropdown>
  );
}
