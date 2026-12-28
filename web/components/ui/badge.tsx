import * as React from "react";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/utils";

const badgeVariants = cva(
  "inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[11px] font-medium tracking-wide transition-colors",
  {
    variants: {
      variant: {
        default: "border-[rgba(99,91,255,0.35)] bg-[rgba(99,91,255,0.14)] text-[#B8B4FF]",
        secondary: "border-[rgba(123,97,255,0.32)] bg-[rgba(123,97,255,0.12)] text-[#C8BEFF]",
        cyan: "border-[rgba(39,197,255,0.3)] bg-[rgba(39,197,255,0.12)] text-[#7EE1FF]",
        success: "border-[rgba(34,197,139,0.32)] bg-[rgba(34,197,139,0.12)] text-[#5CE1B2]",
        warning: "border-[rgba(245,185,66,0.34)] bg-[rgba(245,185,66,0.12)] text-[#F8CB6E]",
        danger: "border-[rgba(240,100,114,0.34)] bg-[rgba(240,100,114,0.13)] text-[#F796A0]",
        outline: "border-[var(--pn-border-strong)] bg-white/[0.025] text-[var(--pn-text-secondary)]",
      },
    },
    defaultVariants: {
      variant: "default",
    },
  },
);

export interface BadgeProps
  extends React.HTMLAttributes<HTMLSpanElement>,
    VariantProps<typeof badgeVariants> {}

export function Badge({ className, variant, ...props }: BadgeProps) {
  return <span className={cn(badgeVariants({ variant }), className)} {...props} />;
}
