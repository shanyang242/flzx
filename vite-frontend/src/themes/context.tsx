import {
  createContext,
  useContext,
  useLayoutEffect,
  useMemo,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";

import { getStoredValue, setStoredValue } from "@/utils/identity-storage";

type ThemeMode = "light" | "dark" | "system";

interface ThemeContextValue {
  mode: ThemeMode;
  effectiveMode: "light" | "dark";
  setMode: (mode: ThemeMode) => void;
}

const ThemeContext = createContext<ThemeContextValue | null>(null);
const MODE_KEY = "flzx:theme";
const darkMode = window.matchMedia("(prefers-color-scheme: dark)");

function readMode(): ThemeMode {
  try {
    const mode = getStoredValue(localStorage, MODE_KEY);

    if (mode === "light" || mode === "dark") return mode;
  } catch {
    // Storage can be disabled. The current tab can still switch modes.
  }

  return "system";
}

function subscribe(onChange: () => void) {
  darkMode.addEventListener("change", onChange);

  return () => darkMode.removeEventListener("change", onChange);
}

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [mode, setPreference] = useState(readMode);
  const systemDark = useSyncExternalStore(subscribe, () => darkMode.matches);
  const effectiveMode =
    mode === "system" ? (systemDark ? "dark" : "light") : mode;

  // index.html sets this class before the first paint.
  useLayoutEffect(() => {
    document.documentElement.classList.toggle("dark", effectiveMode === "dark");
  }, [effectiveMode]);

  const value = useMemo<ThemeContextValue>(
    () => ({
      mode,
      effectiveMode,
      setMode(next) {
        setPreference(next);
        try {
          setStoredValue(localStorage, MODE_KEY, next);
        } catch {
          // Keep the in-memory preference if persistence is unavailable.
        }
      },
    }),
    [mode, effectiveMode],
  );

  return (
    <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>
  );
}

export function useThemeContext() {
  const value = useContext(ThemeContext);

  if (!value) throw new Error("useThemeContext requires a ThemeProvider");

  return value;
}
