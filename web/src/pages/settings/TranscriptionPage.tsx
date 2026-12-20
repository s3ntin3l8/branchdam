import TranscribeStatusCard from "../../components/settings/TranscribeStatusCard";
import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function TranscriptionPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Transcription</SettingsPageTitle>
      <SettingsGroups editor={editor} page="transcription" after={{ "Transcription": <TranscribeStatusCard /> }} />
      <SettingsLoadState editor={editor} />
    </>
  );
}
