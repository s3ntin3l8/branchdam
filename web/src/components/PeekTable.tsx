import type { ComponentPropsWithoutRef } from "react";
import type { Asset } from "../api/types";
import { isPeekKey, usePeek, usePeekTrigger } from "../hooks/usePeek";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import PeekButton from "./PeekButton";
import Thumbnail from "./Thumbnail";

// PeekThumbnail is the table's thumbnail cell: clicking it or the button peeks.
export function PeekThumbnail({ asset }: { asset: Asset }) {
  const trigger = usePeekTrigger(asset);
  return (
    <div
      data-peek-anchor
      className={`group relative h-12 w-12 ${trigger ? "cursor-pointer" : ""}`}
      onClick={
        trigger
          ? (e) => trigger.toggle(e.currentTarget, e.currentTarget.querySelector<HTMLElement>("button") ?? undefined)
          : undefined
      }
    >
      <Thumbnail assetId={asset.id} thumbState={asset.thumbState} alt={asset.fileName} version={thumbnailVersion(asset)} />
      {trigger && (
        <PeekButton
          asset={asset}
          onClick={(e) => trigger.onButtonClick(e, e.currentTarget.parentElement!)}
          className="bottom-0 right-0"
        />
      )}
    </div>
  );
}

// PeekRow is a table row on which P peeks, wherever in the row the focus is.
export function PeekRow({ asset, children, ...props }: { asset: Asset } & ComponentPropsWithoutRef<"tr">) {
  const peek = usePeek();
  return (
    <tr
      {...props}
      onKeyDown={(e) => {
        const anchor = e.currentTarget.querySelector<HTMLElement>("[data-peek-anchor]");
        if (!peek || !anchor || !isPeekKey(e)) return;
        e.preventDefault();
        peek.toggle({ asset, anchor, returnTo: e.target as HTMLElement });
      }}
    >
      {children}
    </tr>
  );
}
