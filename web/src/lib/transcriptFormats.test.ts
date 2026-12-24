import transcribable from "../generated/transcribable-extensions.json";
import { TRANSCRIPT_EXTENSIONS } from "./transcriptFormats";

describe("TRANSCRIPT_EXTENSIONS", () => {
  it("equals the server's transcribable extensions", () => {
    expect([...TRANSCRIPT_EXTENSIONS].sort()).toEqual(transcribable);
  });
});
