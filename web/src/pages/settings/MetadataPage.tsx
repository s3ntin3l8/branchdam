import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function MetadataPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Metadata & lineage</SettingsPageTitle>
      <p className="mb-4 text-sm text-neutral-400">
        The visual-similarity lineage settings only take effect while Smart search is turned on.
      </p>
      <SettingsGroups editor={editor} page="metadata" />
      <SettingsLoadState editor={editor} />
    </>
  );
}
