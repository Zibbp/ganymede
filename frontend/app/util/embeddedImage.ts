/** Build a data URL with the MIME type matching the base64 image payload. */
export const embeddedImageUrl = (data: string): string => {
  if (data.startsWith("data:")) return data;
  if (data.startsWith("UklGR")) return `data:image/webp;base64,${data}`;
  if (data.startsWith("/9j/")) return `data:image/jpeg;base64,${data}`;
  if (data.startsWith("R0lGOD")) return `data:image/gif;base64,${data}`;
  return `data:image/png;base64,${data}`;
};
