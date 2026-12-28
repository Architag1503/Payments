import * as React from "react";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/utils";

const badgeVariants = cva(
  "inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[11px] font-medium tracking-wide transition-colors",
  {
    variants: {
      variant: {
        default: "border-[#4F8CFF]/30 bg-[#4F8CFF]/15 text-[#9EC0FF]",
        secondary: "border-[#815BFF]/30 bg-[#815BFF]/15 text-[#C3B1FF]",
        cyan: "border-[#43D9F5]/30 bg-[#43D9F5]/12 text-[#7CE7FA]",
        success: "border-[#35D6A0]/30 bg-[#35D6A0]/15 text-[#5CE8BA]",
        warning: "border-[#F5B95B]/30 bg-[#F5B95B]/15 text-[#F8CD84]",
        danger: "border-[#F16D83]/30 bg-[#F16D83]/15 text-[#F698A7]",
        outline: "border-slate-400/20 bg-white/[0.03] text-[#9AA8C4]",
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
