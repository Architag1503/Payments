import * as React from "react";
import { cn } from "@/lib/utils";

export const Input = React.forwardRef<HTMLInputElement, React.InputHTMLAttributes<HTMLInputElement>>(
  ({ className, type, ...props }, ref) => (
    <input
      type={type}
      className={cn(
        "flex h-9 w-full rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)] px-3 py-1.5 text-sm text-[var(--pn-text)] transition-colors placeholder:text-[var(--pn-text-muted)] hover:border-white/28 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--pn-primary)] focus-visible:border-[var(--pn-primary)] aria-[invalid=true]:border-[var(--pn-danger)] aria-[invalid=true]:focus-visible:ring-[var(--pn-danger)] disabled:cursor-not-allowed disabled:opacity-50",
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
      "flex min-h-[92px] w-full rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)] px-3 py-2 text-sm text-[var(--pn-text)] transition-colors placeholder:text-[var(--pn-text-muted)] hover:border-white/28 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--pn-primary)] focus-visible:border-[var(--pn-primary)] disabled:cursor-not-allowed disabled:opacity-50",
      className,
    )}
    ref={ref}
    {...props}
  />
));
Textarea.displayName = "Textarea";

export const Label = React.forwardRef<
  HTMLLabelElement,
  React.LabelHTMLAttributes<HTMLLabelElement> & { requiredMark?: boolean }
>(({ className, children, requiredMark, ...props }, ref) => (
  <label
    ref={ref}
    className={cn("inline-flex items-center gap-1 text-xs font-medium text-[var(--pn-text-secondary)] peer-disabled:opacity-70", className)}
    {...props}
  >
    <span>{children}</span>
    {requiredMark ? <span className="text-[var(--pn-danger)]" aria-hidden="true">*</span> : null}
  </label>
));
Label.displayName = "Label";
