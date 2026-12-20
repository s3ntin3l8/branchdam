import { MapSettings } from "../../components/settings/MapSettings";
import { SettingsFieldEditor } from "../../components/settings/SettingsFieldEditor";
import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function MapSettingsPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Map</SettingsPageTitle>
      <SettingsGroups
        editor={editor}
        page="map"
        body={{
          Map: (fields) => (
            <MapSettings
              fields={fields}
              saving={editor.saving}
              onSave={(set, cb) =>
                editor.put.mutate(
                  { set },
                  {
                    onSuccess: () => cb.onSuccess(),
                    onError: (err: unknown) =>
                      cb.onError((err as { message?: string }).message || "Failed to save map settings"),
                  },
                )
              }
              renderField={(f) => (
                <SettingsFieldEditor
                  key={f.key}
                  field={f}
                  saving={editor.saving}
                  secretsAvailable={editor.secretsAvailable}
                  onSave={editor.handleSave}
                  onRevert={editor.handleRevert}
                />
              )}
            />
          ),
        }}
      />
      <SettingsLoadState editor={editor} />
    </>
  );
}
