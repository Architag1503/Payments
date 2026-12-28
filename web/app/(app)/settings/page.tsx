import { SettingsProfilePanel, SettingsShell } from "@/features/settings/SettingsShell";

export default function LegacySettingsPage() {
  return (
    <SettingsShell>
      <SettingsProfilePanel />
    </SettingsShell>
  );
}
