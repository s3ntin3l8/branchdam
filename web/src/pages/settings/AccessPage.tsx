import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function AccessPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Access & security</SettingsPageTitle>
      <SettingsGroups editor={editor} page="access" />
      <SettingsLoadState editor={editor} />
    </>
  );
}
