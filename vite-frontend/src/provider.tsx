import * as React from "react";
import { CircleAlert, CircleCheck, LoaderCircle } from "lucide-react";
import { useHref, useNavigate } from "react-router-dom";
import { Toaster } from "react-hot-toast";

import { HeroUIProvider } from "@/shadcn-bridge/heroui/system";
import { ThemeProvider } from "@/themes/context";

export interface ProvidersProps {
  children: React.ReactNode;
}

export function Provider({ children }: ProvidersProps) {
  const navigate = useNavigate();

  return (
    <HeroUIProvider navigate={navigate} useHref={useHref}>
      <ThemeProvider>
        {children}
        <Toaster
          position="top-center"
          toastOptions={{
            className: "panel-toast",
            duration: 2400,
            success: {
              icon: (
                <CircleCheck
                  aria-hidden
                  className="size-5 shrink-0 text-success"
                />
              ),
            },
            error: {
              icon: (
                <CircleAlert
                  aria-hidden
                  className="size-5 shrink-0 text-danger"
                />
              ),
            },
            loading: {
              icon: (
                <LoaderCircle
                  aria-hidden
                  className="size-5 shrink-0 text-primary motion-safe:animate-spin"
                />
              ),
            },
            style: {
              background: "var(--content1)",
              color: "var(--foreground)",
              border: "1px solid var(--divider)",
              borderRadius: "12px",
              padding: "9px 12px",
              boxShadow:
                "0 8px 24px -4px rgb(0 0 0 / 0.12), 0 2px 6px -1px rgb(0 0 0 / 0.06)",
              fontSize: "14px",
            },
          }}
        />
      </ThemeProvider>
    </HeroUIProvider>
  );
}
