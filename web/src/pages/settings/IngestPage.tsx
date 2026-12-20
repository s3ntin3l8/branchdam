import RepathCard from "../../components/settings/RepathCard";
import UploadRefileCard from "../../components/settings/UploadRefileCard";
import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function IngestSettingsPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Ingest & naming</SettingsPageTitle>
      <SettingsGroups editor={editor} page="ingest" />
      <RepathCard />
      <UploadRefileCard />
      <SettingsLoadState editor={editor} />
    </>
  );
}
