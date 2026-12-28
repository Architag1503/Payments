import * as React from "react";
import { Slot } from "@radix-ui/react-slot";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/utils";

const buttonVariants = cva(
  "inline-flex items-center justify-center gap-2 whitespace-nowrap rounded-lg text-sm font-medium transition-all duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--pn-primary)] focus-visible:ring-offset-2 focus-visible:ring-offset-[var(--pn-bg)] disabled:pointer-events-none disabled:opacity-45 cursor-pointer [&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0",
  {
    variants: {
      variant: {
        default:
          "bg-[var(--pn-primary)] text-white shadow-[inset_0_1px_0_rgba(255,255,255,0.22),0_8px_20px_-8px_rgba(99,91,255,0.65)] hover:bg-[var(--pn-primary-hover)] active:scale-[0.99]",
        white:
          "bg-[#F5F7FC] text-[#080B12] font-semibold shadow-[0_6px_18px_-6px_rgba(255,255,255,0.25)] hover:bg-white active:scale-[0.99]",
        secondary:
          "bg-[var(--pn-surface-elevated)] text-[var(--pn-text)] border border-[var(--pn-border-strong)] hover:bg-[#1E2A40] hover:border-white/25",
        outline:
          "border border-[var(--pn-border-strong)] bg-transparent text-[var(--pn-text)] hover:bg-[var(--pn-surface)] hover:border-white/30",
        ghost:
          "text-[var(--pn-text-secondary)] hover:text-[var(--pn-text)] hover:bg-white/[0.06]",
        destructive:
          "bg-[rgba(240,100,114,0.14)] text-[#F6929D] border border-[rgba(240,100,114,0.34)] hover:bg-[rgba(240,100,114,0.22)]",
        cyan: "bg-[rgba(39,197,255,0.14)] text-[#6ED8FF] border border-[rgba(39,197,255,0.32)] hover:bg-[rgba(39,197,255,0.22)]",
      },
      size: {
        default: "h-9 px-4 py-2",
        sm: "h-8 rounded-md px-3 text-xs",
        lg: "h-11 rounded-xl px-6 text-sm font-semibold",
        icon: "h-9 w-9",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  },
);

export interface ButtonProps
  extends React.ButtonHTMLAttributes<HTMLButtonElement>,
    VariantProps<typeof buttonVariants> {
  asChild?: boolean;
}

const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(
  ({ className, variant, size, asChild = false, ...props }, ref) => {
    const Comp = asChild ? Slot : "button";
    return (
      <Comp className={cn(buttonVariants({ variant, size, className }))} ref={ref} {...props} />
    );
  },
);
Button.displayName = "Button";

export { Button, buttonVariants };
