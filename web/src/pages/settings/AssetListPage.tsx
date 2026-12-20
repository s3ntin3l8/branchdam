import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function AssetListSettingsPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Asset list</SettingsPageTitle>
      <SettingsGroups editor={editor} page="asset-list" />
      <SettingsLoadState editor={editor} />
    </>
  );
}
