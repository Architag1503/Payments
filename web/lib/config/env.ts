export type DataMode = "mock" | "api";

export const publicConfig = {
  appUrl: process.env.NEXT_PUBLIC_APP_URL || "http://localhost:3000",
  dataMode: ((process.env.NEXT_PUBLIC_DATA_MODE || "mock").toLowerCase() === "api"
    ? "api"
    : "mock") as DataMode,
} as const;

export function isMockMode(mode?: DataMode): boolean {
  return (mode ?? publicConfig.dataMode) === "mock";
}
