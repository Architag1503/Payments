import * as React from "react";
import { cn } from "@/lib/utils";

export const Input = React.forwardRef<HTMLInputElement, React.InputHTMLAttributes<HTMLInputElement>>(
  ({ className, type, ...props }, ref) => (
    <input
      type={type}
      className={cn(
        "flex h-10 w-full rounded-lg border border-slate-400/20 bg-[#0C1224] px-3 py-2 text-sm text-[#F5F7FF] placeholder:text-[#6F7F9E] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[#4F8CFF] focus-visible:border-[#4F8CFF] disabled:cursor-not-allowed disabled:opacity-50",
        className,
      )}
      ref={ref}
      {...props}
    />
  ),
);
Input.displayName = "Input";

export const Textarea = React.forwardRef<
  HTMLTextAreaElement,
  React.TextareaHTMLAttributes<HTMLTextAreaElement>
>(({ className, ...props }, ref) => (
  <textarea
    className={cn(
      "flex min-h-[92px] w-full rounded-lg border border-slate-400/20 bg-[#0C1224] px-3 py-2 text-sm text-[#F5F7FF] placeholder:text-[#6F7F9E] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[#4F8CFF] disabled:cursor-not-allowed disabled:opacity-50",
      className,
    )}
    ref={ref}
    {...props}
  />
));
Textarea.displayName = "Textarea";

export const Label = React.forwardRef<
  HTMLLabelElement,
  React.LabelHTMLAttributes<HTMLLabelElement>
>(({ className, ...props }, ref) => (
  <label
    ref={ref}
    className={cn("text-xs font-medium text-[#C2CCE0] peer-disabled:opacity-70", className)}
    {...props}
  />
));
Label.displayName = "Label";
