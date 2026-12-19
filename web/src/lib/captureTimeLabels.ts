// Names for the captureTimeSource values the server reports.
export const captureTimeLabels = new Map([
  ["exif_offset", "Camera time with zone"],
  ["exif_local", "Camera local time"],
  ["sony_xml", "Sony clip metadata"],
  ["keys", "QuickTime Keys"],
  ["xmp", "XMP"],
  ["quicktime_utc", "QuickTime UTC"],
  ["quicktime_utc_end", "QuickTime UTC (end of recording, corrected)"],
  ["client", "Time sent by the uploading device"],
  ["filename", "Date in the file name"],
  ["upload_time", "Upload time (no capture time found)"],
  ["user", "Set by hand"],
]);
