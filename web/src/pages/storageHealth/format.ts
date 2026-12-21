export function formatRelativeTime(unixSecs: number): string {
  if (unixSecs <= 0) return "never";
  const deltaSecs = Math.max(0, Math.floor(Date.now() / 1000) - unixSecs);
  if (deltaSecs < 60) return `${deltaSecs}s ago`;
  const deltaMins = Math.floor(deltaSecs / 60);
  if (deltaMins < 60) return `${deltaMins}m ago`;
  const deltaHours = Math.floor(deltaMins / 60);
  if (deltaHours < 24) return `${deltaHours}h ago`;
  const deltaDays = Math.floor(deltaHours / 24);
  return `${deltaDays}d ago`;
}

export function formatDuration(durationMs: number): string {
  if (durationMs <= 0) return "0ms";
  if (durationMs < 1000) return `${durationMs}ms`;
  return `${(durationMs / 1000).toFixed(1)}s`;
}
