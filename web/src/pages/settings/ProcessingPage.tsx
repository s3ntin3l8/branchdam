import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsLinkCard, SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import ThumbnailLutsCard from "../../components/settings/ThumbnailLutsCard";
import { ThumbnailRetryCard } from "../../components/settings/ThumbnailRetryCard";
import ThumbnailStatusCard from "../../components/settings/ThumbnailStatusCard";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function ProcessingSettingsPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Processing & performance</SettingsPageTitle>
      <SettingsLinkCard
        title="Live processing status"
        description="See what the background workers are doing right now, and which assets failed."
        to="/processing"
        label="Open Processing"
      />
      <SettingsGroups
        editor={editor}
        page="processing"
        inside={{
          Thumbnails: (
            <>
              <ThumbnailStatusCard />
              <ThumbnailLutsCard />
            </>
          ),
        }}
      />
      <ThumbnailRetryCard />
      <SettingsLoadState editor={editor} />
    </>
  );
}
