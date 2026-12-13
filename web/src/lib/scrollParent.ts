// The element that scrolls `el`: the app scrolls inside <main>, not the
// window.
export function scrollParentOf(el: Element): Element {
  for (let node = el.parentElement; node; node = node.parentElement) {
    if (node.tagName === "MAIN" || /(auto|scroll)/.test(getComputedStyle(node).overflowY)) return node;
  }
  return document.scrollingElement ?? document.documentElement;
}
