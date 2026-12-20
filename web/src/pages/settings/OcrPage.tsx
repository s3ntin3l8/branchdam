import OcrStatusCard from "../../components/settings/OcrStatusCard";
import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function OcrPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>On-screen text</SettingsPageTitle>
      <SettingsGroups editor={editor} page="ocr" after={{ "OCR": <OcrStatusCard /> }} />
      <SettingsLoadState editor={editor} />
    </>
  );
}
