import { cn } from "@/lib/utils";

interface PaynestLogoProps {
  collapsed?: boolean;
  size?: "sm" | "md" | "lg";
  className?: string;
}

export function PaynestLogo({ collapsed = false, size = "md", className }: PaynestLogoProps) {
  const dim = size === "sm" ? 28 : size === "lg" ? 38 : 32;

  return (
    <span className={cn("inline-flex items-center gap-2.5 select-none", className)}>
      <svg
        width={dim}
        height={dim}
        viewBox="0 0 40 40"
        fill="none"
        xmlns="http://www.w3.org/2000/svg"
        aria-hidden="true"
        className="shrink-0"
      >
        <defs>
          <linearGradient id="pn-bg-grad" x1="2" y1="2" x2="38" y2="38" gradientUnits="userSpaceOnUse">
            <stop offset="0%" stopColor="#16213A" />
            <stop offset="100%" stopColor="#090D18" />
          </linearGradient>
          <linearGradient id="pn-stroke-grad" x1="10" y1="10" x2="30" y2="30" gradientUnits="userSpaceOnUse">
            <stop offset="0%" stopColor="#27C5FF" />
            <stop offset="55%" stopColor="#635BFF" />
            <stop offset="100%" stopColor="#9D97FF" />
          </linearGradient>
        </defs>
        <rect
          x="2"
          y="2"
          width="36"
          height="36"
          rx="10"
          fill="url(#pn-bg-grad)"
          stroke="rgba(255,255,255,0.16)"
        />
        <path
          d="M14 29.5V11H22.2C25.8 11 28.6 13.5 28.6 16.8C28.6 20.1 25.8 22.6 22.2 22.6H14"
          stroke="url(#pn-stroke-grad)"
          strokeWidth="3.1"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        <path d="M19.2 16.8H22.2" stroke="#27C5FF" strokeWidth="2.3" strokeLinecap="round" />
        <circle cx="28.6" cy="16.8" r="2.3" fill="#27C5FF" />
        <circle cx="14" cy="29.5" r="2.1" fill="#635BFF" />
      </svg>
      {!collapsed && (
        <span className="flex items-baseline gap-1.5 tracking-[-0.025em]">
          <span
            className={cn(
              "font-semibold text-[var(--pn-text)]",
              size === "sm" ? "text-base" : size === "lg" ? "text-xl" : "text-[17px]",
            )}
          >
            Paynest
          </span>
        </span>
      )}
    </span>
  );
}
