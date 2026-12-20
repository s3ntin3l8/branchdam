import { AppearanceSettings } from "../../components/settings/AppearanceSettings";
import { SettingsLinkCard, SettingsPageTitle } from "../../components/settings/SettingsPageParts";

export default function AppearancePage() {
  return (
    <>
      <SettingsPageTitle>Appearance</SettingsPageTitle>
      <AppearanceSettings />
      <SettingsLinkCard
        title="Account"
        description="Set up multi-factor authentication and manage your personal access tokens."
        to="/account"
        label="Open Account"
      />
    </>
  );
}
