import FaceStatusCard from "../../components/settings/FaceStatusCard";
import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function FacesPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Faces</SettingsPageTitle>
      <SettingsGroups editor={editor} page="faces" after={{ "Faces": <FaceStatusCard /> }} />
      <SettingsLoadState editor={editor} />
    </>
  );
}
