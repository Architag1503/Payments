import { Badge } from "@/components/ui/badge";

export default function TermsPage() {
  return (
    <div className="mx-auto max-w-4xl space-y-6 px-4 py-16 sm:px-6 lg:px-8">
      <Badge variant="outline">LEGAL</Badge>
      <h1 className="text-3xl font-semibold text-[#F5F7FF]">Terms of Service</h1>
      <p className="text-sm leading-relaxed text-[#9AA8C4]">
        Paynest is the frontend interface for the Payments Go Microservices reference architecture.
        When operated in mock mode, all transactions, balances, and links are synthetic demonstration records and no real money is moved.
      </p>
      <p className="text-sm leading-relaxed text-[#9AA8C4]">
        Operators deploying this platform into production environments are responsible for independent compliance reviews, key rotation schedules, and financial licensing requirements.
      </p>
    </div>
  );
}
