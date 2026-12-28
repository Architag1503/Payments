import * as React from "react";
import { Slot } from "@radix-ui/react-slot";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/utils";

const buttonVariants = cva(
  "inline-flex items-center justify-center gap-2 whitespace-nowrap rounded-lg text-sm font-medium transition-all duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[#4F8CFF] focus-visible:ring-offset-2 focus-visible:ring-offset-[#070B18] disabled:pointer-events-none disabled:opacity-50 cursor-pointer [&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0",
  {
    variants: {
      variant: {
        default:
          "bg-gradient-to-r from-[#4F8CFF] to-[#6D5BFF] text-white shadow-[0_6px_24px_-6px_rgba(79,140,255,0.65)] hover:brightness-110 active:scale-[0.99]",
        secondary:
          "bg-[#17223B] text-[#F5F7FF] border border-slate-400/20 hover:bg-[#1E2C4D] hover:border-slate-300/30",
        outline:
          "border border-slate-400/20 bg-transparent text-[#F5F7FF] hover:bg-[#111A30] hover:border-[#4F8CFF]/50",
        ghost: "text-[#9AA8C4] hover:text-[#F5F7FF] hover:bg-white/[0.06]",
        destructive:
          "bg-[#F16D83]/15 text-[#F16D83] border border-[#F16D83]/30 hover:bg-[#F16D83]/25",
        cyan: "bg-[#43D9F5]/15 text-[#43D9F5] border border-[#43D9F5]/30 hover:bg-[#43D9F5]/25",
      },
      size: {
        default: "h-10 px-4 py-2",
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
