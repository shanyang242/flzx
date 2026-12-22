import * as React from "react";

import { IconSvgProps } from "@/types";

/** The space between the two paths forms the Z in FLZX. See public/favicon.svg. */
export const Logo: React.FC<IconSvgProps> = ({
  size = 36,
  height,
  ...props
}) => (
  <svg
    aria-hidden="true"
    fill="none"
    height={size || height}
    viewBox="0 0 100 100"
    width={size || height}
    {...props}
  >
    <g className="fill-foreground">
      <path d="M1 44V32C1 15 14 3 31 3H75C96 3 102 21 92 35C82 49 60 63 44 63L62 38C68 29 69 26 65 26H30C17 26 4 34 1 44Z" />
      <path d="M100 47V71C100 86 89 97 74 97H24C9 97 0 87 0 75C0 55 28 34 52 36L29 68C26 72 25 75 30 74C43 73 53 73 64 73C80 73 96 61 100 47Z" />
    </g>
  </svg>
);

export const BackIcon = ({
  size = 24,
  width,
  height,
  ...props
}: IconSvgProps) => (
  <svg
    aria-hidden="true"
    focusable="false"
    height={size || height}
    role="presentation"
    viewBox="0 0 24 24"
    width={size || width}
    {...props}
  >
    <path
      d="M15 19l-7-7 7-7"
      fill="none"
      stroke="currentColor"
      strokeLinecap="round"
      strokeLinejoin="round"
      strokeWidth="2"
    />
  </svg>
);
