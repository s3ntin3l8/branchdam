import AssistantTagRevert from "../../components/AssistantTagRevert";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { TagRulesSettings } from "../../components/settings/TagRulesSettings";

export default function TagRulesPage() {
  return (
    <>
      <SettingsPageTitle>Tag rules</SettingsPageTitle>
      <AssistantTagRevert />
      <TagRulesSettings />
    </>
  );
}
