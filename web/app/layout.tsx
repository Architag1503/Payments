import type { Metadata } from "next";
import { GeistSans } from "geist/font/sans";
import { GeistMono } from "geist/font/mono";
import { AppProviders } from "@/providers/AppProviders";
import "./globals.css";

export const metadata: Metadata = {
  title: {
    default: "Paynest — Modern Payment Infrastructure & Financial Operations",
    template: "%s | Paynest",
  },
  description:
    "Move Money. Build Momentum. Intelligent double-entry ledgers, saga transfers, multi-currency FX, real-time risk screening, and signed webhooks.",
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en" className={`dark ${GeistSans.variable} ${GeistMono.variable}`}>
      <body className="min-h-screen bg-[#070B18] font-sans text-[#F5F7FF] antialiased">
        <AppProviders>{children}</AppProviders>
      </body>
    </html>
  );
}
