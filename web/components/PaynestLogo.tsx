import { cn } from "@/lib/utils";

interface PaynestLogoProps {
  collapsed?: boolean;
  size?: "sm" | "md" | "lg";
  className?: string;
}

export function PaynestLogo({ collapsed = false, size = "md", className }: PaynestLogoProps) {
  const dim = size === "sm" ? 28 : size === "lg" ? 40 : 34;

  return (
    <span className={cn("inline-flex items-center gap-2.5 select-none", className)}>
      <svg
        width={dim}
        height={dim}
        viewBox="0 0 40 40"
        fill="none"
        xmlns="http://www.w3.org/2000/svg"
        aria-hidden="true"
        className="shrink-0 drop-shadow-[0_0_12px_rgba(79,140,255,0.35)]"
      >
        <defs>
          <linearGradient id="pn-bg-grad" x1="2" y1="2" x2="38" y2="38" gradientUnits="userSpaceOnUse">
            <stop offset="0%" stopColor="#16254A" />
            <stop offset="100%" stopColor="#0C1224" />
          </linearGradient>
          <linearGradient id="pn-stroke-grad" x1="8" y1="8" x2="32" y2="32" gradientUnits="userSpaceOnUse">
            <stop offset="0%" stopColor="#43D9F5" />
            <stop offset="50%" stopColor="#4F8CFF" />
            <stop offset="100%" stopColor="#815BFF" />
          </linearGradient>
        </defs>
        <rect x="2" y="2" width="36" height="36" rx="10" fill="url(#pn-bg-grad)" stroke="rgba(148,163,184,0.22)" />
        {/* Stem + connected payment loop forming a geometric P */}
        <path
          d="M14 30V11H22.5C26.09 11 29 13.686 29 17C29 20.314 26.09 23 22.5 23H14"
          stroke="url(#pn-stroke-grad)"
          strokeWidth="3.2"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        {/* Movement vector arc & network settle node */}
        <path
          d="M19.5 17H22.5"
          stroke="#43D9F5"
          strokeWidth="2.4"
          strokeLinecap="round"
        />
        <circle cx="29" cy="17" r="2.6" fill="#43D9F5" />
        <circle cx="14" cy="30" r="2.2" fill="#815BFF" />
      </svg>
      {!collapsed && (
        <span className="flex items-baseline gap-1.5 tracking-tight">
          <span
            className={cn(
              "font-semibold text-[#F5F7FF]",
              size === "sm" ? "text-base" : size === "lg" ? "text-2xl" : "text-lg",
            )}
          >
            Paynest
          </span>
          <span className="h-1.5 w-1.5 rounded-full bg-[#43D9F5]" aria-hidden="true" />
        </span>
      )}
    </span>
  );
}
