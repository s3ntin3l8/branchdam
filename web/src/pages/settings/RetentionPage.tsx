import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function RetentionPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Storage & retention</SettingsPageTitle>
      <SettingsGroups editor={editor} page="retention" />
      <SettingsLoadState editor={editor} />
    </>
  );
}
