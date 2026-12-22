import {
  GitBranch,
  LayoutGrid,
  Link2,
  Menu,
  Server,
  UserRound,
} from "lucide-react";
import React from "react";
import { useNavigate, useLocation } from "react-router-dom";

import { BrandLogo } from "@/components/brand-logo";
import { SegmentIndicator } from "@/components/segment-indicator";
import { siteConfig } from "@/config/site";
import { useRouteTransition } from "@/hooks/useRouteTransition";
import { useScrollTopOnPathChange } from "@/hooks/useScrollTopOnPathChange";
import { useI18n } from "@/i18n";
import { isAdmin } from "@/utils/auth";

interface TabItem {
  path: string;
  label: string;
  icon: React.ReactNode;
}

// The bar follows the server → tunnel → forward flow; settings and user
// management are under 更多.
const adminTabItems: TabItem[] = [
  {
    path: "/dashboard",
    label: "概览",
    icon: <LayoutGrid className="h-5 w-5" strokeWidth={1.75} />,
  },
  {
    path: "/node",
    label: "服务器",
    icon: <Server className="h-5 w-5" strokeWidth={1.75} />,
  },
  {
    path: "/tunnel",
    label: "隧道",
    icon: <GitBranch className="h-5 w-5" strokeWidth={1.75} />,
  },
  {
    path: "/forward",
    label: "转发",
    icon: <Link2 className="h-5 w-5" strokeWidth={1.75} />,
  },
  {
    path: "/profile",
    label: "更多",
    icon: <Menu className="h-5 w-5" strokeWidth={1.75} />,
  },
];

const userTabItems: TabItem[] = [
  {
    path: "/dashboard",
    label: "概览",
    icon: <LayoutGrid className="h-5 w-5" strokeWidth={1.75} />,
  },
  {
    path: "/forward",
    label: "转发",
    icon: <Link2 className="h-5 w-5" strokeWidth={1.75} />,
  },
  {
    path: "/profile",
    label: "我的",
    icon: <UserRound className="h-5 w-5" strokeWidth={1.75} />,
  },
];

export default function H5Layout({ children }: { children: React.ReactNode }) {
  const navigate = useNavigate();
  const location = useLocation();
  const admin = isAdmin();
  const { t } = useI18n();
  const tabItems = admin ? adminTabItems : userTabItems;
  const activePath =
    admin && ["/config", "/user"].includes(location.pathname)
      ? "/profile"
      : location.pathname;
  const activeIndex = tabItems.findIndex((item) => item.path === activePath);

  useScrollTopOnPathChange();
  const transition = useRouteTransition();

  return (
    <div className="h5-shell flex flex-col min-h-screen bg-mesh-gradient">
      {/* 顶部导航栏：与灰色页面同色，像 iOS 的大标题页 */}
      <header className="h-[calc(2.75rem+var(--safe-area-top))] safe-top flex-shrink-0 flex items-center px-4 relative z-10">
        <div className="flex min-w-0 items-center gap-2">
          <BrandLogo size={20} />
          <span className="truncate text-sm font-semibold text-foreground">
            {siteConfig.name}
          </span>
        </div>
      </header>

      {/* 主内容区域 */}
      {/* overflow-x: clip keeps a page sliding in from the side from adding
          a horizontal scrollbar, without breaking sticky bars inside. */}
      <main className="flex-1 overflow-x-clip">
        <div key={location.pathname} className={transition}>
          {children}
        </div>
      </main>

      {/* 给悬浮 Tabbar 腾出空间 */}
      <div aria-hidden className="h-[calc(5rem+var(--safe-area-bottom))]" />

      {/* 底部悬浮 Tabbar：圆角胶囊，选中项带底色。纯色不加模糊，滚动更流畅 */}
      <nav className="fixed inset-x-3 bottom-[calc(0.5rem+var(--safe-area-bottom))] z-30 flex h-[3.75rem] items-center rounded-[1.75rem] border border-divider bg-content1 p-1 shadow-[0_6px_24px_rgba(0,0,0,0.08)] dark:bg-default-50 dark:shadow-none">
        <SegmentIndicator
          className="rounded-3xl bg-default-100 dark:bg-default-200"
          count={tabItems.length}
          index={activeIndex}
          inset="inset-1"
        />
        {tabItems.map((item, index) => {
          const isActive = index === activeIndex;

          return (
            <button
              key={item.path}
              aria-current={isActive ? "page" : undefined}
              className={`flex h-full min-w-0 flex-1 flex-col items-center justify-center rounded-3xl transition-[color,scale] duration-200 motion-safe:active:scale-95 ${
                isActive
                  ? "text-foreground [&_svg]:stroke-[2.25]"
                  : "text-muted-data hover:text-foreground"
              }`}
              onClick={() => navigate(item.path)}
            >
              <div className="mb-0.5 flex-shrink-0">{item.icon}</div>
              <span className="max-w-full truncate px-1 text-xs font-medium">
                {t(item.label)}
              </span>
            </button>
          );
        })}
      </nav>
    </div>
  );
}
