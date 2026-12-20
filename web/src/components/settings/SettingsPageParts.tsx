import type { ReactNode } from "react";
import { Link } from "react-router";

// The h2 every Settings page opens with.
export function SettingsPageTitle({ children }: { children: ReactNode }) {
  return <h2 className="mb-4 text-lg font-semibold text-neutral-200">{children}</h2>;
}

// A card that points at another page of the app (Companion Pairing,
// Processing, Account) instead of holding settings of its own.
export function SettingsLinkCard({
  title,
  description,
  to,
  label,
}: {
  title: string;
  description: string;
  to: string;
  label: string;
}) {
  return (
    <div className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4">
      <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">{title}</h3>
      <p className="mb-3 text-sm text-neutral-200">{description}</p>
      <Link
        to={to}
        className="inline-block rounded bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500"
      >
        {label}
      </Link>
    </div>
  );
}
