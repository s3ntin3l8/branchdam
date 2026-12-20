import { useEffect, useRef, useState } from "react";
import { NavLink, useLocation, useNavigate } from "react-router";
import type { SettingsField } from "../../api/types";
import type { SettingsCategory } from "./settingsPages";
import { focusSettingsField, searchSettings, type SettingsSearchResult } from "./settingsSearch";

interface SettingsLayoutProps {
  categories: SettingsCategory[];
  // Registry fields the filter box searches (none for a non-admin).
  fields?: SettingsField[];
  children: React.ReactNode;
}

// Pages grouped under their sidebar section, in the order the sections first
// appear in `categories`.
function bySection(categories: SettingsCategory[]): Array<[string, SettingsCategory[]]> {
  const sections = new Map<string, SettingsCategory[]>();
  for (const cat of categories) {
    const list = sections.get(cat.section) ?? [];
    list.push(cat);
    sections.set(cat.section, list);
  }
  return Array.from(sections.entries());
}

const settingsPath = (id: string) => `/settings/${id}`;

// SettingsLayout is the Settings shell: a grouped sidebar of links (a select
// on small screens, so it does not push the content off-screen) beside the
// routed page.
export function SettingsLayout({ categories, fields = [], children }: SettingsLayoutProps) {
  const navigate = useNavigate();
  const [filter, setFilter] = useState("");
  const [pendingKey, setPendingKey] = useState<string | null>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const results = searchSettings(filter, categories, fields);
  const filtering = filter.trim() !== "";

  // After choosing a field, wait for its page to render the row (pages load
  // their settings asynchronously), then scroll to it and focus its input.
  useEffect(() => {
    const root = contentRef.current;
    if (!pendingKey || !root) return;
    const stop = () => {
      observer.disconnect();
      window.clearTimeout(timer);
    };
    const finish = () => {
      stop();
      setPendingKey(null);
    };
    const attempt = () => {
      if (focusSettingsField(root, pendingKey)) finish();
    };
    const observer = new MutationObserver(attempt);
    const timer = window.setTimeout(finish, 5000);
    observer.observe(root, { childList: true, subtree: true });
    attempt();
    return stop;
  }, [pendingKey]);

  const choose = (r: SettingsSearchResult) => {
    setFilter("");
    setPendingKey(r.fieldKey ?? null);
    navigate(settingsPath(r.page.id));
  };
  const { pathname } = useLocation();
  const sections = bySection(categories);
  const current = categories.find((c) => pathname.replace(/\/+$/, "") === settingsPath(c.id));

  return (
    <div className="flex flex-col gap-4 md:flex-row md:gap-6">
      {categories.length > 0 && (
        <div className="md:hidden">
          <select
            aria-label="Settings page"
            value={current?.id ?? ""}
            onChange={(e) => navigate(settingsPath(e.target.value))}
            className="w-full rounded border border-neutral-700 bg-neutral-900 px-3 py-2 text-sm text-neutral-200"
          >
            {!current && <option value="" disabled />}
            {sections.map(([section, pages]) => (
              <optgroup key={section} label={section}>
                {pages.map((cat) => (
                  <option key={cat.id} value={cat.id}>
                    {cat.label}
                  </option>
                ))}
              </optgroup>
            ))}
          </select>
        </div>
      )}
      {categories.length > 0 && (
        <nav aria-label="Settings" className="hidden w-52 shrink-0 md:block">
          <div className="sticky top-6 space-y-4">
            <input
              type="search"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Escape" && filter) {
                  e.preventDefault();
                  setFilter("");
                } else if (e.key === "Enter" && results.length > 0) {
                  e.preventDefault();
                  choose(results[0]);
                }
              }}
              aria-label="Filter settings"
              placeholder="Filter settings"
              className="w-full rounded border border-neutral-700 bg-neutral-900 px-3 py-1.5 text-sm text-neutral-200 placeholder:text-neutral-500"
            />
            {filtering && (
              <ul data-testid="settings-filter-results" className="space-y-0.5">
                {results.length === 0 ? (
                  <li className="px-3 py-1.5 text-sm text-neutral-500">No settings match</li>
                ) : (
                  results.map((r) => (
                    <li key={r.id}>
                      <button
                        type="button"
                        onClick={() => choose(r)}
                        className="block w-full rounded px-3 py-1.5 text-left text-sm text-neutral-300 hover:bg-neutral-900 hover:text-neutral-100"
                      >
                        {r.fieldLabel ? `${r.fieldLabel} — ${r.page.label}` : r.page.label}
                      </button>
                    </li>
                  ))
                )}
              </ul>
            )}
            {!filtering && sections.map(([section, pages]) => (
              <div key={section}>
                <h2 className="mb-1 px-3 text-xs font-semibold uppercase tracking-wider text-neutral-500">{section}</h2>
                <ul className="space-y-0.5">
                  {pages.map((cat) => (
                    <li key={cat.id}>
                      <NavLink
                        to={settingsPath(cat.id)}
                        className={({ isActive }) =>
                          `block rounded px-3 py-1.5 text-sm font-medium ${
                            isActive
                              ? "bg-neutral-800 text-neutral-100"
                              : "text-neutral-400 hover:bg-neutral-900 hover:text-neutral-200"
                          }`
                        }
                      >
                        {cat.label}
                      </NavLink>
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </div>
        </nav>
      )}
      <div ref={contentRef} data-testid="settings-page" className="min-w-0 flex-1 max-w-6xl pb-[40vh]">{children}</div>
    </div>
  );
}
