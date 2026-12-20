import LLMStatusCard from "../../components/settings/LLMStatusCard";
import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";

export default function LlmPage() {
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>LLM & summaries</SettingsPageTitle>
      <SettingsGroups editor={editor} page="llm" after={{ "LLM": <LLMStatusCard /> }} />
      <SettingsLoadState editor={editor} />
    </>
  );
}
