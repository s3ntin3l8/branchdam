// errorMessage is the text to show a user for a thrown value. String(err) would
// prefix an Error with its name ("ApiError: ...").
export function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}
