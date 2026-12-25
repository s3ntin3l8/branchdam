import { ImmichPeopleCard } from "../../components/settings/ImmichPeopleCard";
import { PathRewritesEditor } from "../../components/settings/PathRewritesEditor";
import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsLinkCard, SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function ConnectionsPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Connections</SettingsPageTitle>
      <SettingsLinkCard
        title="Companion Pairing"
        description="Manage paired mobile devices (Android, iOS), rotate keys, and revoke lost devices."
        to="/companion"
        label="Open Companion Pairing"
      />
      <SettingsGroups editor={editor} page="connections" />
      <ImmichPeopleCard />
      <PathRewritesEditor
        field={editor.fieldFor("pathRewrites")}
        saving={editor.saving}
        loading={editor.isLoading}
        loadFailed={Boolean(editor.error)}
        onSave={editor.handleSave}
        onRevert={editor.handleRevert}
      />
      <SettingsLoadState editor={editor} />
    </>
  );
}
