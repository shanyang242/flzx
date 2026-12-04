import { useState, useEffect, useLayoutEffect, useRef } from "react";
import { useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { Palette, Server, Settings2, Shield } from "lucide-react";
import toast from "react-hot-toast";

import { Button } from "@/shadcn-bridge/heroui/button";
import { Input } from "@/shadcn-bridge/heroui/input";
import { Spinner } from "@/shadcn-bridge/heroui/spinner";
import { Switch } from "@/shadcn-bridge/heroui/switch";
import { Select, SelectItem } from "@/shadcn-bridge/heroui/select";
import { updateConfigs } from "@/api";
import { AnimatedPage } from "@/components/animated-page";
import { PageHeader } from "@/components/page-kit";
import { ThemeSettings } from "@/components/theme-settings";
import { useI18n } from "@/i18n";
import { useH5Mode } from "@/hooks/useH5Mode";
import {
  consumeInAppBack,
  historyIndex,
  isBrowserBack,
  markInAppBack,
} from "@/hooks/useRouteTransition";
import {
  type ConfigSearchHit,
  ConfigCard,
  ConfigCardGrid,
  ConfigIndex,
  ConfigLayoutContext,
  ConfigSearchBox,
  ConfigSearchResults,
  ConfigSection,
  ConfigTopNav,
  Field,
} from "@/pages/config/section";
import { isAdmin } from "@/utils/auth";
import { getCachedConfigs, configCache, updateSiteConfig } from "@/config/site";
import {
  convertBrandAssetToPngDataURL,
  isPngDataURL,
  type BrandAssetKind,
} from "@/utils/brand-asset";

interface ConfigItem {
  key: string;
  label: string;
  placeholder?: string;
  description?: string;
  type: "input" | "switch" | "select" | "bg_image";
  options?: { label: string; value: string; description?: string }[];
  dependsOn?: string; // 依赖的配置项key
  dependsValue?: string; // 依赖的配置项值
}

type BgImageKey = "app_bg_image" | "app_bg_image_light" | "app_bg_image_dark";

const BRAND_PREVIEW_KEYS = ["app_logo", "app_favicon"] as const;

type BrandPreviewKey = (typeof BRAND_PREVIEW_KEYS)[number];

const isBrandPreviewKey = (key: string): key is BrandPreviewKey =>
  BRAND_PREVIEW_KEYS.includes(key as BrandPreviewKey);

const BRAND_FILE_ACCEPT = "image/png,image/jpeg,image/webp,image/svg+xml";

const toBrandAssetKind = (key: BrandPreviewKey): BrandAssetKind => {
  return key === "app_logo" ? "logo" : "favicon";
};

// 网站配置项定义
const CONFIG_ITEMS: ConfigItem[] = [
  {
    key: "app_bg_image",
    label: "背景壁纸",
    description: "亮色、暗色可各设一张，没设的用默认背景；保存后随外观模式切换",
    type: "bg_image",
  },
  {
    key: "ip",
    label: "面板后端地址",
    placeholder: "https://panel.example.com:443",
    description:
      "服务器连接面板用，默认使用 HTTPS，连接失败不会降级；不加密的后端需显式填写 http://IP:端口，仅用于受信任网络",
    type: "input",
  },
  {
    key: "app_name",
    label: "应用名称",
    placeholder: "请输入应用名称",
    description: "显示在浏览器标签页和导航栏",
    type: "input",
  },
  {
    key: "app_logo",
    label: "导航栏图标",
    description: "页面左上角的图标，建议方形图片，自动转为 96×96 PNG",
    type: "input",
  },
  {
    key: "app_favicon",
    label: "浏览器标签图标",
    description: "浏览器标签页上的小图标，建议方形图片，自动转为 64×64 PNG",
    type: "input",
  },
  {
    key: "hide_footer_brand",
    label: "隐藏底部 FLZX 版权",
    description: "开启后页面底部不再显示 Powered by FLZX",
    type: "switch",
  },
  {
    key: "forward_compact_mode",
    label: "规则页面精简模式",
    description: "规则列表使用 2.1.6-alpha8 的样式，对所有用户生效",
    type: "switch",
  },
  {
    key: "captcha_enabled",
    label: "启用验证码",
    description: "登录时需要通过 Cloudflare Turnstile 验证",
    type: "switch",
  },
  {
    key: "cloudflare_site_key",
    label: "Turnstile 站点密钥（Site Key）",
    placeholder: "请输入站点密钥",
    description: "在 Cloudflare Turnstile 后台获取",
    type: "input",
    dependsOn: "captcha_enabled",
    dependsValue: "true",
  },
  {
    key: "cloudflare_secret_key",
    label: "Turnstile 私钥（Secret Key）",
    placeholder: "请输入私钥",
    description: "与站点密钥成对使用",
    type: "input",
    dependsOn: "captcha_enabled",
    dependsValue: "true",
  },
  {
    key: "github_proxy_enabled",
    label: "开启 GitHub 加速",
    description: "服务器安装和内核下载经代理，适合 GitHub 访问受限的地区",
    type: "switch",
  },
  {
    key: "github_proxy_url",
    label: "加速地址",
    placeholder: "https://gcode.hostcentral.cc",
    description: "GitHub 下载加速代理地址，供服务器安装脚本与内核下载使用",
    type: "input",
    dependsOn: "github_proxy_enabled",
    dependsValue: "true",
  },
];

// 初始化时从缓存读取配置，避免闪烁
const getInitialConfigs = (): Record<string, string> => {
  if (typeof window === "undefined") return {};

  const configKeys = [
    "app_name",
    "captcha_enabled",
    "cloudflare_site_key",
    "cloudflare_secret_key",
    "forward_compact_mode",
    "ip",
    "app_logo",
    "app_favicon",
    "app_bg_image",
    "app_bg_image_light",
    "app_bg_image_dark",
    "github_proxy_enabled",
    "github_proxy_url",
    "hide_footer_brand",
  ];
  const initialConfigs: Record<string, string> = {};

  try {
    configKeys.forEach((key) => {
      const cachedValue = localStorage.getItem("vite_config_" + key);

      if (cachedValue) {
        initialConfigs[key] = cachedValue;
      }
    });
  } catch {}

  return initialConfigs;
};

type SectionKey = "basic" | "appearance" | "security" | "network";

// The groups in page order: desktop tabs, the phone's list.
const SECTIONS: Array<[SectionKey, string]> = [
  ["basic", "基本"],
  ["appearance", "外观"],
  ["security", "安全"],
  ["network", "下载加速"],
];

const SECTION_ICONS: Record<SectionKey, React.ReactNode> = {
  basic: <Settings2 />,
  appearance: <Palette />,
  security: <Shield />,
  network: <Server />,
};

const isSectionKey = (v: string | null): v is SectionKey =>
  SECTIONS.some(([key]) => key === v);

// Settings the search finds besides CONFIG_ITEMS: the fields of the groups
// drawn by their own components, by the label they show.
const SEARCH_EXTRA: Array<[SectionKey, string, string?]> = [
  ["appearance", "主题", "配色、浅色 / 深色"],
];

// 每个分组包含的配置项，用于判断分组是否有未保存的修改
const SECTION_CONFIG_KEYS: Partial<Record<SectionKey, string[]>> = {
  basic: ["app_name", "ip", "app_logo", "app_favicon", "hide_footer_brand"],
  appearance: [
    "app_bg_image",
    "app_bg_image_light",
    "app_bg_image_dark",
    "forward_compact_mode",
  ],
  security: ["captcha_enabled", "cloudflare_site_key", "cloudflare_secret_key"],
  network: ["github_proxy_enabled", "github_proxy_url"],
};

const describeBackground = (value?: string) => {
  if (!value || value === "wallpaper") return "默认纯色背景";
  if (value === "theme") return "自适应纯色";
  if (/^(https?:|data:|\/|blob:)/.test(value)) return "自定义图片";

  return `纯色 ${value}`;
};

const DEFAULT_GITHUB_PROXY = "https://gcode.hostcentral.cc";

export default function ConfigPage() {
  const { t: tr } = useI18n();
  const navigate = useNavigate();
  const location = useLocation();
  const isH5 = useH5Mode();
  // The open group is in the address (?section=), so the browser's back and
  // the phone's swipe back return to the list instead of leaving the page.
  // Desktop shows one group under the tabs; a phone lists the groups and
  // opens one at a time.
  const [searchParams, setSearchParams] = useSearchParams();
  const sectionParam = searchParams.get("section");
  const active: SectionKey | null = isSectionKey(sectionParam)
    ? sectionParam
    : null;
  const shown: SectionKey | null = active ?? (isH5 ? null : "basic");
  const [visited, setVisited] = useState<ReadonlySet<string>>(new Set());
  const [transition, setTransition] = useState<"push" | "pop" | null>(null);
  const [query, setQuery] = useState("");
  const prevShown = useRef(shown);
  const prevIndex = useRef(historyIndex());

  useLayoutEffect(() => {
    if (shown && !visited.has(shown)) {
      setVisited((v) => new Set(v).add(shown));
    }
    if (prevShown.current === shown) return;
    // A browser back (iOS swipe back) is animated by the browser already.
    const browserBack = isBrowserBack(prevIndex.current, historyIndex());

    consumeInAppBack();
    prevIndex.current = historyIndex();
    if (isH5 && !browserBack) setTransition(shown ? "push" : "pop");
    prevShown.current = shown;
    // The phone scrolls the document, the desktop layout its <main>.
    window.scrollTo({ top: 0 });
    document.querySelector("main")?.scrollTo({ top: 0 });
  }, [shown, isH5, visited]);

  const openSection = (key: SectionKey, replace = false) =>
    setSearchParams(
      { section: key },
      // Opened from the list: a history entry, so back returns to it.
      { replace, state: replace ? undefined : { fromIndex: true } },
    );
  const backToIndex = () => {
    if ((location.state as { fromIndex?: boolean } | null)?.fromIndex) {
      markInAppBack();
      navigate(-1);
    } else {
      setSearchParams({}, { replace: true });
    }
  };
  const layout = {
    mode: isH5 ? ("stack" as const) : ("split" as const),
    active: shown,
    visited,
    transition,
    onTransitionEnd: () => setTransition(null),
    back: backToIndex,
  };

  // A search result: open its group, then bring the setting into view.
  const pickSearchHit = (hit: ConfigSearchHit) => {
    setQuery("");
    openSection(hit.section as SectionKey, !isH5);
    window.setTimeout(() => {
      const root = document.getElementById(`config-${hit.section}`);
      const label = Array.from(
        root?.querySelectorAll<HTMLElement>("p, h3, label, span") ?? [],
      ).find((el) => el.textContent?.trim().startsWith(hit.label));
      const target =
        label?.closest<HTMLElement>("[data-field]") ?? label ?? null;

      if (!target) return;
      target.scrollIntoView({ block: "center", behavior: "smooth" });
      target.classList.remove("config-field-flash");
      void target.offsetWidth;
      target.classList.add("config-field-flash");
    }, 320);
  };
  const initialConfigs = getInitialConfigs();
  const [configs, setConfigs] =
    useState<Record<string, string>>(initialConfigs);
  const [loading, setLoading] = useState(
    Object.keys(initialConfigs).length === 0,
  );
  const [saving, setSaving] = useState(false);
  const [hasChanges, setHasChanges] = useState(false);
  const [originalConfigs, setOriginalConfigs] =
    useState<Record<string, string>>(initialConfigs);

  const logoFileInputRef = useRef<HTMLInputElement>(null);
  const faviconFileInputRef = useRef<HTMLInputElement>(null);
  const bgImageFileInputRefs = useRef<
    Partial<Record<BgImageKey, HTMLInputElement>>
  >({});
  const [bgImageUploading, setBgImageUploading] = useState<BgImageKey | null>(
    null,
  );
  const [previewLoadFailed, setPreviewLoadFailed] = useState<
    Partial<Record<BrandPreviewKey, boolean>>
  >({});
  const [brandUploading, setBrandUploading] = useState<
    Partial<Record<BrandPreviewKey, boolean>>
  >({});

  // 权限检查
  useEffect(() => {
    if (!isAdmin()) {
      toast.error("权限不足，只有管理员可以访问此页面");
      navigate("/dashboard", { replace: true });

      return;
    }
  }, [navigate]);

  // 加载配置数据（优先从缓存）
  const loadConfigs = async (currentConfigs?: Record<string, string>) => {
    const configsToCompare = currentConfigs || configs;
    const hasInitialData = Object.keys(configsToCompare).length > 0;

    // 如果已有缓存数据，不显示loading，静默更新
    if (!hasInitialData) {
      setLoading(true);
    }

    try {
      const configData = await getCachedConfigs();

      // 只有在数据有变化时才更新
      const hasDataChanged =
        JSON.stringify(configData) !== JSON.stringify(configsToCompare);

      if (hasDataChanged) {
        setConfigs(configData);
        setOriginalConfigs({ ...configData });
        setHasChanges(false);
      } else {
      }
    } catch {
      // 只有在没有缓存数据时才显示错误
      if (!hasInitialData) {
        toast.error("加载配置出错，请重试");
      }
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    const timer = setTimeout(() => {
      loadConfigs(initialConfigs);
    }, 100);

    return () => clearTimeout(timer);
  }, []);

  const handleConfigChange = (key: string, value: string) => {
    const newConfigs = { ...configs, [key]: value };

    setConfigs(newConfigs);

    if (isBrandPreviewKey(key)) {
      setPreviewLoadFailed((prev) => ({ ...prev, [key]: false }));
    }

    const hasChangesNow =
      Object.keys(newConfigs).some(
        (k) => newConfigs[k] !== originalConfigs[k],
      ) ||
      Object.keys(originalConfigs).some(
        (k) => originalConfigs[k] !== newConfigs[k],
      );

    setHasChanges(hasChangesNow);
  };

  // 保存配置
  const handleSave = async () => {
    setSaving(true);
    try {
      const changedKeys = Object.keys(configs).filter(
        (key) => configs[key] !== originalConfigs[key],
      );

      if (changedKeys.length === 0) {
        setHasChanges(false);

        return;
      }

      const changedPayload: Record<string, string> = {};

      changedKeys.forEach((key) => {
        changedPayload[key] = configs[key] || "";
      });

      const response = await updateConfigs(changedPayload);

      if (response.code === 0) {
        toast.success("配置保存成功");

        Object.entries(configs).forEach(([key, value]) => {
          configCache.set(key, value);
        });

        setOriginalConfigs({ ...configs });
        setHasChanges(false);

        if (
          changedKeys.some((key) =>
            [
              "app_name",
              "app_logo",
              "app_favicon",
              "app_bg_image",
              "app_bg_image_light",
              "app_bg_image_dark",
            ].includes(key),
          )
        ) {
          await updateSiteConfig(configs);
        }

        // 触发配置更新事件，通知其他组件
        window.dispatchEvent(
          new CustomEvent("configUpdated", {
            detail: { changedKeys },
          }),
        );
      } else {
        toast.error("保存配置失败: " + response.msg);
      }
    } catch {
      toast.error("保存配置出错，请重试");
    } finally {
      setSaving(false);
    }
  };

  // 检查配置项是否应该显示（依赖检查）
  const shouldShowItem = (item: ConfigItem): boolean => {
    if (!item.dependsOn || !item.dependsValue) {
      return true;
    }

    return configs[item.dependsOn] === item.dependsValue;
  };

  const getBrandInputRef = (key: BrandPreviewKey) => {
    return key === "app_logo" ? logoFileInputRef : faviconFileInputRef;
  };

  const triggerBrandFilePicker = (key: BrandPreviewKey) => {
    if (brandUploading[key]) {
      return;
    }

    getBrandInputRef(key).current?.click();
  };

  const clearBrandAsset = (key: BrandPreviewKey) => {
    handleConfigChange(key, "");
    setPreviewLoadFailed((prev) => ({ ...prev, [key]: false }));
  };

  const handleBrandFileChange = async (
    key: BrandPreviewKey,
    event: React.ChangeEvent<HTMLInputElement>,
  ) => {
    const file = event.target.files?.[0];

    if (!file) {
      return;
    }

    setBrandUploading((prev) => ({ ...prev, [key]: true }));

    try {
      const pngDataURL = await convertBrandAssetToPngDataURL(
        file,
        toBrandAssetKind(key),
      );

      handleConfigChange(key, pngDataURL);
      toast.success(
        key === "app_logo" ? "导航栏图标上传成功" : "浏览器标签图标上传成功",
      );
    } catch (error) {
      const message =
        error instanceof Error ? error.message : "图片处理失败，请重试";

      toast.error(message);
    } finally {
      setBrandUploading((prev) => ({ ...prev, [key]: false }));
      event.target.value = "";
    }
  };

  const handleBgImageUpload = async (
    e: React.ChangeEvent<HTMLInputElement>,
    key: BgImageKey,
  ) => {
    const file = e.target.files?.[0];

    if (!file) return;

    if (!file.type.startsWith("image/")) {
      toast.error("只能上传图片文件");

      return;
    }

    setBgImageUploading(key);
    try {
      const compressedImage = await new Promise<string>((resolve, reject) => {
        const reader = new FileReader();

        reader.onload = (event) => {
          const img = new Image();

          img.onload = () => {
            const canvas = document.createElement("canvas");
            let width = img.width;
            let height = img.height;
            const MAX_WIDTH = 1920;
            const MAX_HEIGHT = 1080;

            if (width > height) {
              if (width > MAX_WIDTH) {
                height = Math.round((height * MAX_WIDTH) / width);
                width = MAX_WIDTH;
              }
            } else {
              if (height > MAX_HEIGHT) {
                width = Math.round((width * MAX_HEIGHT) / height);
                height = MAX_HEIGHT;
              }
            }

            canvas.width = width;
            canvas.height = height;
            const ctx = canvas.getContext("2d");

            if (!ctx) {
              reject(new Error("Canvas context is null"));

              return;
            }
            ctx.drawImage(img, 0, 0, width, height);

            // Output as webp for better compression
            const dataUrl = canvas.toDataURL("image/webp", 0.8);

            resolve(dataUrl);
          };
          img.onerror = () => reject(new Error("图片加载失败"));
          img.src = event.target?.result as string;
        };
        reader.onerror = () => reject(new Error("文件读取失败"));
        reader.readAsDataURL(file);
      });

      handleConfigChange(key, compressedImage);
      toast.success("壁纸上传成功，保存配置后生效");
    } catch (error) {
      toast.error(error instanceof Error ? error.message : "图片处理失败");
    } finally {
      setBgImageUploading(null);
      e.target.value = "";
    }
  };

  const renderBgImageUploader = (key: BgImageKey, label: string) => {
    const bgImage = configs[key] || "";
    const isDefault = key === "app_bg_image";
    const isImage =
      bgImage.startsWith("http") ||
      bgImage.startsWith("data:") ||
      bgImage.startsWith("/") ||
      bgImage.startsWith("blob:");
    const isTheme = bgImage === "theme";
    // "wallpaper" was the built-in picture, since removed: shown as default.
    const isSolidColor =
      bgImage && !isImage && !isTheme && bgImage !== "wallpaper";
    const isChanged = configs[key] !== originalConfigs[key];

    return (
      <div
        className={`flex flex-col gap-2 rounded-lg border p-3 ${
          isChanged ? "border-warning-300" : "border-divider"
        }`}
      >
        <div className="flex items-baseline justify-between gap-2">
          <p className="text-sm font-medium">{label}</p>
          <p className="truncate text-xs text-default-500">
            {!isDefault && !bgImage
              ? "未单独设置，使用默认背景"
              : describeBackground(bgImage)}
          </p>
        </div>

        {bgImage && isImage && (
          <img
            alt={`${label}预览`}
            className="h-20 w-full rounded-md border border-divider object-cover"
            src={bgImage}
          />
        )}

        {bgImage && isSolidColor && (
          <div
            className="h-10 rounded-md border border-divider"
            style={{ backgroundColor: bgImage }}
          />
        )}

        <div className="flex flex-wrap items-center gap-2">
          <input
            ref={(node) => {
              if (node) bgImageFileInputRefs.current[key] = node;
            }}
            accept="image/*"
            className="hidden"
            type="file"
            onChange={(event) => void handleBgImageUpload(event, key)}
          />
          <Button
            isDisabled={bgImageUploading !== null && bgImageUploading !== key}
            isLoading={bgImageUploading === key}
            size="sm"
            variant="flat"
            onPress={() => bgImageFileInputRefs.current[key]?.click()}
          >
            上传图片
          </Button>
          {isDefault && (
            <Button
              isDisabled={bgImageUploading !== null || bgImage === "#ffffff"}
              size="sm"
              variant="flat"
              onPress={() => handleConfigChange(key, "#ffffff")}
            >
              白色纯色
            </Button>
          )}
          {bgImage && (
            <Button
              color="danger"
              isDisabled={bgImageUploading !== null}
              size="sm"
              variant="flat"
              onPress={() => handleConfigChange(key, "")}
            >
              {isDefault ? "恢复默认纯色" : "清除"}
            </Button>
          )}
        </div>
      </div>
    );
  };

  const renderBrandPreview = (key: BrandPreviewKey) => {
    const previewUrl = (configs[key] || "").trim();
    const appNamePreview = (configs.app_name || "").trim() || "应用名称";
    const failed = previewLoadFailed[key] === true;
    const showImage = previewUrl.length > 0 && !failed;

    return (
      <div className="flex min-w-0 flex-1 items-center rounded-md border border-divider bg-background px-2 py-1.5">
        {key === "app_logo" ? (
          <div className="flex min-w-0 items-center gap-2">
            {showImage ? (
              <img
                alt="导航栏图标预览"
                className="h-6 w-6 shrink-0 rounded-sm border border-divider object-cover"
                src={previewUrl}
                onError={() =>
                  setPreviewLoadFailed((prev) => ({ ...prev, [key]: true }))
                }
                onLoad={() =>
                  setPreviewLoadFailed((prev) => ({ ...prev, [key]: false }))
                }
              />
            ) : (
              <div className="h-6 w-6 shrink-0 rounded-sm bg-default-200" />
            )}
            <span className="truncate text-sm font-semibold">
              {appNamePreview}
            </span>
          </div>
        ) : (
          <div className="flex min-w-0 items-center gap-2 rounded bg-default-100 px-2 py-0.5">
            {showImage ? (
              <img
                alt="浏览器标签图标预览"
                className="h-4 w-4 shrink-0 rounded-sm object-contain"
                src={previewUrl}
                onError={() =>
                  setPreviewLoadFailed((prev) => ({ ...prev, [key]: true }))
                }
                onLoad={() =>
                  setPreviewLoadFailed((prev) => ({ ...prev, [key]: false }))
                }
              />
            ) : (
              <div className="h-4 w-4 shrink-0 rounded-sm bg-default-300" />
            )}
            <span className="truncate text-xs text-default-600">
              {appNamePreview}
            </span>
          </div>
        )}
      </div>
    );
  };

  const renderBrandAssetUploader = (
    key: BrandPreviewKey,
    isChanged: boolean,
  ) => {
    const value = (configs[key] || "").trim();
    const uploading = brandUploading[key] === true;
    const failed = previewLoadFailed[key] === true;

    return (
      <div
        className={`space-y-1.5 rounded-lg border p-2 ${
          isChanged ? "border-warning-300" : "border-divider"
        }`}
      >
        <input
          ref={getBrandInputRef(key)}
          accept={BRAND_FILE_ACCEPT}
          className="hidden"
          disabled={uploading}
          type="file"
          onChange={(event) => {
            void handleBrandFileChange(key, event);
          }}
        />

        <div className="flex items-center gap-2">
          {renderBrandPreview(key)}
          <Button
            className="shrink-0"
            isLoading={uploading}
            size="sm"
            variant="flat"
            onPress={() => triggerBrandFilePicker(key)}
          >
            {value.length > 0 ? "替换" : "上传"}
          </Button>
          <Button
            className="shrink-0"
            color="danger"
            isDisabled={value.length === 0 || uploading}
            size="sm"
            variant="flat"
            onPress={() => clearBrandAsset(key)}
          >
            清除
          </Button>
        </div>

        {value.length > 0 && failed ? (
          <p className="text-xs text-danger">图片加载失败，请重新上传</p>
        ) : null}

        {value.length > 0 && !isPngDataURL(value) ? (
          <p className="text-xs text-warning-600 dark:text-warning-400">
            当前是旧版 URL 配置，建议重新上传图片以启用无闪烁加载
          </p>
        ) : null}
      </div>
    );
  };

  // 渲染不同类型的配置项
  const renderConfigItem = (item: ConfigItem) => {
    const isChanged =
      hasChanges && configs[item.key] !== originalConfigs[item.key];

    switch (item.type) {
      case "bg_image":
        return (
          <div className="grid grid-cols-1 gap-2 lg:grid-cols-2">
            <div className="lg:col-span-2">
              {renderBgImageUploader("app_bg_image", "默认背景")}
            </div>
            {renderBgImageUploader("app_bg_image_light", "亮色模式壁纸")}
            {renderBgImageUploader("app_bg_image_dark", "暗色模式壁纸")}
          </div>
        );

      case "input": {
        if (isBrandPreviewKey(item.key)) {
          return renderBrandAssetUploader(item.key, isChanged);
        }

        return (
          <Input
            aria-label={item.label}
            classNames={{
              input: "text-sm",
              inputWrapper: isChanged
                ? "border-warning-300 data-[hover=true]:border-warning-400"
                : "",
            }}
            placeholder={item.placeholder}
            size="sm"
            type="text"
            value={configs[item.key] ?? ""}
            variant="bordered"
            onChange={(e) => handleConfigChange(item.key, e.target.value)}
          />
        );
      }

      case "switch":
        return (
          <Switch
            aria-label={item.label}
            className={isChanged ? "ring-2 ring-warning-300" : undefined}
            isSelected={configs[item.key] === "true"}
            size="sm"
            onValueChange={(checked) =>
              handleConfigChange(item.key, checked ? "true" : "false")
            }
          />
        );

      case "select":
        return (
          <Select
            aria-label={item.label}
            classNames={{
              trigger: isChanged
                ? "border-warning-300 data-[hover=true]:border-warning-400"
                : "",
            }}
            placeholder="请选择验证码类型"
            selectedKeys={configs[item.key] ? [configs[item.key]] : []}
            size="sm"
            variant="bordered"
            onSelectionChange={(keys) => {
              const selectedKey = Array.from(keys)[0] as string;

              if (selectedKey) {
                handleConfigChange(item.key, selectedKey);
              }
            }}
          >
            {item.options?.map((option) => (
              <SelectItem key={option.value} description={option.description}>
                {option.label}
              </SelectItem>
            )) || []}
          </Select>
        );

      default:
        return null;
    }
  };

  // 一个配置项：标题、控件、简短说明；开关放在右侧
  const renderItem = (key: string) => {
    const item = CONFIG_ITEMS.find((i) => i.key === key);

    if (!item || !shouldShowItem(item)) return null;

    return (
      <Field
        key={item.key}
        help={item.description}
        inline={item.type === "switch"}
        label={tr(item.label)}
      >
        {renderConfigItem(item)}
        {item.key === "github_proxy_url" && renderGithubProxyPresets()}
      </Field>
    );
  };

  // Quick picks for 加速地址: public GitHub proxy.
  const renderGithubProxyPresets = () => {
    const current = (configs.github_proxy_url || "").replace(/\/+$/, "");

    return (
      <div className="mt-2 flex flex-wrap items-center gap-2">
        <Button
          color={current === DEFAULT_GITHUB_PROXY ? "primary" : "default"}
          size="sm"
          variant={current === DEFAULT_GITHUB_PROXY ? "solid" : "bordered"}
          onPress={() =>
            handleConfigChange("github_proxy_url", DEFAULT_GITHUB_PROXY)
          }
        >
          公共加速站
        </Button>
      </div>
    );
  };

  if (loading) {
    return (
      <div className="flex items-center justify-center min-h-[400px]">
        <Spinner label={tr("加载配置中...")} size="lg" />
      </div>
    );
  }

  const sectionChanged = (key: SectionKey) =>
    (SECTION_CONFIG_KEYS[key] ?? []).some(
      (k) => configs[k] !== originalConfigs[k],
    );

  const sectionProps = (key: SectionKey) => ({
    id: key,
    changed: sectionChanged(key),
  });

  const onOff = (key: string, on = tr("开"), off = tr("关")) =>
    configs[key] === "true" ? on : off;

  const summaries: Record<SectionKey, React.ReactNode> = {
    basic: `${configs.app_name || tr("未设置")} · ${
      configs.ip || tr("未设置")
    }`,
    appearance: `${tr(describeBackground(configs.app_bg_image))} · ${tr("规则页面精简模式")} ${onOff(
      "forward_compact_mode",
    )}`,
    security: `${tr("启用验证码")} ${onOff("captcha_enabled")}`,
    network: `${tr("开启 GitHub 加速")} ${onOff("github_proxy_enabled")}`,
  };

  const searchText = query.trim().toLowerCase();
  const searchHits: ConfigSearchHit[] = !searchText
    ? []
    : [
        ...SECTIONS.flatMap(([key, title]) =>
          (SECTION_CONFIG_KEYS[key] ?? [])
            .flatMap((k) => {
              const item = CONFIG_ITEMS.find((i) => i.key === k);

              return item
                ? [[key, tr(item.label), item.description] as const]
                : [];
            })
            .map(([key, label, help]) => ({
              section: key,
              sectionTitle: tr(title),
              icon: SECTION_ICONS[key],
              label,
              help,
            })),
        ),
        ...SEARCH_EXTRA.map(([key, label, help]) => ({
          section: key,
          sectionTitle: tr(SECTIONS.find(([k]) => k === key)?.[1] ?? key),
          icon: SECTION_ICONS[key],
          label: tr(label),
          help,
        })),
        // A group's own name finds the group.
        ...SECTIONS.map(([key, title]) => ({
          section: key,
          sectionTitle: tr("分组"),
          icon: SECTION_ICONS[key],
          label: tr(title),
          help: undefined,
        })),
      ].filter((hit) =>
        `${hit.label} ${hit.help ?? ""} ${hit.sectionTitle}`
          .toLowerCase()
          .includes(searchText),
      );

  const sectionCategory: Record<SectionKey, string> = {
    basic: tr("常规"),
    appearance: tr("常规"),
    security: tr("安全与网络"),
    network: tr("安全与网络"),
  };

  const navItems = SECTIONS.map(([key, title]) => ({
    id: key,
    title: tr(title),
    icon: SECTION_ICONS[key],
    summary: summaries[key],
    changed: sectionChanged(key),
    category: sectionCategory[key],
  }));

  const changedCount = Object.keys({ ...configs, ...originalConfigs }).filter(
    (k) => configs[k] !== originalConfigs[k],
  ).length;

  const handleDiscard = () => {
    setConfigs({ ...originalConfigs });
    setHasChanges(false);
    toast(tr("已放弃未保存的修改"));
  };

  const sectionsBody = (
    <div hidden={!!searchText}>
      <ConfigSection
        {...sectionProps("basic")}
        summary={summaries.basic}
        title={tr("基本")}
      >
        <ConfigCardGrid>
          <ConfigCard title={tr("面板信息")}>
            {renderItem("app_name")}
            {renderItem("ip")}
          </ConfigCard>
          <ConfigCard title={tr("品牌与图标")}>
            {renderItem("app_logo")}
            {renderItem("app_favicon")}
            <div className="border-t border-divider/70 pt-3">
              {renderItem("hide_footer_brand")}
            </div>
          </ConfigCard>
        </ConfigCardGrid>
      </ConfigSection>

      <ConfigSection
        {...sectionProps("appearance")}
        summary={summaries.appearance}
        title={tr("外观")}
      >
        <ConfigCardGrid>
          <ConfigCard
            description={tr("切换即生效，不需要保存")}
            title={tr("主题")}
          >
            <div className="[&_[data-slot=card-content]]:p-0! [&_h2]:hidden [&>[data-slot=card]]:rounded-none! [&>[data-slot=card]]:border-0! [&>[data-slot=card]]:bg-none! [&>[data-slot=card]]:shadow-none! [&>[data-slot=card]]:backdrop-blur-none!">
              <ThemeSettings />
            </div>
          </ConfigCard>
          <ConfigCard title={tr("背景与界面偏好")}>
            {renderItem("app_bg_image")}
            <div className="border-t border-divider/70 pt-3">
              {renderItem("forward_compact_mode")}
            </div>
          </ConfigCard>
        </ConfigCardGrid>
      </ConfigSection>

      <ConfigSection
        {...sectionProps("security")}
        summary={summaries.security}
        title={tr("安全")}
      >
        <ConfigCardGrid>
          <ConfigCard title={tr("人机验证")}>
            {renderItem("captcha_enabled")}
            {renderItem("cloudflare_site_key")}
            {renderItem("cloudflare_secret_key")}
          </ConfigCard>
          <ConfigCard title={tr("账户密码")}>
            <Field
              inline
              help={tr("修改管理员用户名与登录密码，修改后需重新登录")}
              label={tr("用户名与密码")}
            >
              <Button
                size="sm"
                variant="flat"
                onPress={() => navigate("/profile")}
              >
                {tr("前往修改")}
              </Button>
            </Field>
          </ConfigCard>
        </ConfigCardGrid>
      </ConfigSection>

      <ConfigSection
        {...sectionProps("network")}
        summary={summaries.network}
        title={tr("下载加速")}
      >
        <ConfigCard title={tr("下载加速")}>
          {renderItem("github_proxy_enabled")}
          {renderItem("github_proxy_url")}
        </ConfigCard>
      </ConfigSection>
    </div>
  );

  const unsavedBar = hasChanges && (
    <div
      className={`sticky z-20 mt-4 flex items-center gap-2 rounded-xl border border-warning-200 bg-background/95 px-3.5 py-2.5 shadow-sm backdrop-blur dark:border-warning-900/50 ${
        isH5 ? "bottom-[calc(5rem+var(--safe-area-bottom))]" : "bottom-4"
      }`}
    >
      <span className="min-w-0 flex-1 truncate text-xs font-medium text-warning-700 dark:text-warning-300">
        {tr("有 {count} 项修改尚未保存", { count: Math.max(1, changedCount) })}
      </span>
      <Button
        className="shrink-0"
        isDisabled={saving}
        size="sm"
        variant="light"
        onPress={handleDiscard}
      >
        {tr("放弃")}
      </Button>
      <Button
        className="shrink-0"
        color="primary"
        isLoading={saving}
        size="sm"
        onPress={handleSave}
      >
        {saving ? tr("保存中...") : tr("保存")}
      </Button>
    </div>
  );

  return (
    <AnimatedPage
      className={
        isH5
          ? // The phone layout supplies the grey page.
            "overflow-x-clip px-4 pb-6 pt-2"
          : "px-4 py-6 lg:px-10 lg:py-8"
      }
    >
      {isH5 ? (
        !shown && (
          <PageHeader
            description={tr("面板名称、外观、安全与下载加速")}
            title={tr("网站配置")}
          />
        )
      ) : (
        <div className="mb-5 flex flex-wrap items-end justify-between gap-4">
          <div className="min-w-0">
            <h1 className="page-title text-xl font-semibold tracking-tight">
              {tr("网站配置")}
            </h1>
            <p className="mt-1 truncate text-xs text-default-400">
              {tr("面板名称、外观、安全与下载加速")}
            </p>
          </div>
          <div className="w-full sm:w-64">
            <ConfigSearchBox value={query} onChange={setQuery} />
          </div>
        </div>
      )}

      <ConfigLayoutContext.Provider value={layout}>
        {isH5 ? (
          <>
            {!shown && (
              <div className="mb-4">
                <ConfigSearchBox value={query} onChange={setQuery} />
              </div>
            )}
            {searchText && (
              <ConfigSearchResults hits={searchHits} onPick={pickSearchHit} />
            )}
            {shown === null && !searchText && (
              <ConfigIndex
                items={navItems}
                onOpen={(id) => openSection(id as SectionKey)}
              />
            )}
            {sectionsBody}
            {unsavedBar}
          </>
        ) : (
          <div>
            {!searchText && (
              <ConfigTopNav
                active={shown ?? "basic"}
                items={navItems}
                onOpen={(id) => {
                  setQuery("");
                  openSection(id as SectionKey, true);
                }}
              />
            )}
            {searchText && (
              <div className="overflow-hidden rounded-xl border border-divider bg-content1">
                <ConfigSearchResults hits={searchHits} onPick={pickSearchHit} />
              </div>
            )}
            {sectionsBody}
            {unsavedBar}
          </div>
        )}
      </ConfigLayoutContext.Provider>
    </AnimatedPage>
  );
}
