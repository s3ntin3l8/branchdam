import { useLocationFacets } from "../hooks/queries";

// LocationSelect picks a ?location= filter value from the library's places,
// cities and countries. The asset list and the New collection dialog share it.
export default function LocationSelect({
  id,
  value,
  onChange,
}: {
  id: string;
  value: string;
  onChange: (value: string) => void;
}) {
  const { data: locationFacets } = useLocationFacets();
  return (
    <select
      id={id}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
    >
      <option value="">Any Location</option>
      {value &&
        !(locationFacets?.countries ?? []).some((c) => (c.country || c.countryCode) === value) &&
        !(locationFacets?.cities ?? []).some((c) => c.city === value) &&
        !(locationFacets?.places ?? []).some((p) => p.name === value) && (
          <option value={value}>{value}</option>
        )}
      {(locationFacets?.places ?? []).length > 0 && (
        <optgroup label="Places">
          {locationFacets!.places.map((p) => (
            <option key={p.id} value={p.name}>
              {p.name} ({p.count})
            </option>
          ))}
        </optgroup>
      )}
      {(() => {
        const byName = new Map<
          string,
          { city: string; admin1: string; countryCode: string; count: number; ambiguous: boolean }
        >();
        for (const c of locationFacets?.cities ?? []) {
          const existing = byName.get(c.city);
          if (!existing) {
            byName.set(c.city, { ...c, ambiguous: false });
          } else {
            existing.count += c.count;
            existing.ambiguous = true;
          }
        }
        const cities = Array.from(byName.values());
        return (
          cities.length > 0 && (
            <optgroup label="Cities">
              {cities.map((c) => (
                <option key={c.city} value={c.city}>
                  {c.city}
                  {!c.ambiguous && c.admin1 ? `, ${c.admin1}` : ""}
                  {!c.ambiguous && c.countryCode ? `, ${c.countryCode}` : ""} ({c.count})
                </option>
              ))}
            </optgroup>
          )
        );
      })()}
      {(locationFacets?.countries ?? []).length > 0 && (
        <optgroup label="Countries">
          {locationFacets!.countries.map((c) => (
            <option key={c.countryCode || c.country} value={c.country || c.countryCode}>
              {c.country || c.countryCode} ({c.count})
            </option>
          ))}
        </optgroup>
      )}
    </select>
  );
}
