import { CameraClockOffsetsEditor } from "../../components/settings/CameraClockOffsetsEditor";
import { CameraNamesSettings } from "../../components/settings/CameraNamesSettings";
import { CameraTimezonesEditor } from "../../components/settings/CameraTimezonesEditor";
import { CaptureTimezoneBackfillCard } from "../../components/settings/CaptureTimezoneBackfillCard";
import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function CamerasPage() {
  const editor = useSettingsEditor();
  const loadFailed = Boolean(editor.error);
  return (
    <>
      <SettingsPageTitle>Cameras & time</SettingsPageTitle>
      <CameraClockOffsetsEditor
        field={editor.fieldFor("cameraClockOffsets")}
        saving={editor.saving}
        loading={editor.isLoading}
        loadFailed={loadFailed}
        onSave={editor.handleSave}
        onRevert={editor.handleRevert}
      />
      <CameraNamesSettings
        field={editor.fieldFor("cameraNames")}
        saving={editor.saving}
        loadFailed={loadFailed}
        onSave={editor.handleSave}
      />
      <CameraTimezonesEditor
        field={editor.fieldFor("cameraTimezones")}
        saving={editor.saving}
        loading={editor.isLoading}
        loadFailed={loadFailed}
        onSave={editor.handleSave}
        onRevert={editor.handleRevert}
      />
      <SettingsGroups editor={editor} page="cameras" />
      <CaptureTimezoneBackfillCard />
      <SettingsLoadState editor={editor} />
    </>
  );
}
