import SmartSearchStatusCard from "../../components/settings/SmartSearchStatusCard";
import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function SmartSearchPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Smart search</SettingsPageTitle>
      <SettingsGroups editor={editor} page="smart-search" after={{ "Smart search": <SmartSearchStatusCard /> }} />
      <SettingsLoadState editor={editor} />
    </>
  );
}
