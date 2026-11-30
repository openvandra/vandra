import {
  File01Icon,
  FileAudioIcon,
  FileCodeIcon,
  FileImageIcon,
  FileSpreadsheetIcon,
  FileTextIcon,
  FileVideoIcon,
  FileZipIcon,
} from "@hugeicons/core-free-icons";

const byExtension: Record<string, typeof File01Icon> = {
  xlsx: FileSpreadsheetIcon,
  xls: FileSpreadsheetIcon,
  csv: FileSpreadsheetIcon,
  tsv: FileSpreadsheetIcon,
  numbers: FileSpreadsheetIcon,
  ods: FileSpreadsheetIcon,
  zip: FileZipIcon,
  gz: FileZipIcon,
  tgz: FileZipIcon,
  tar: FileZipIcon,
  "7z": FileZipIcon,
  rar: FileZipIcon,
  xz: FileZipIcon,
  pdf: FileTextIcon,
  doc: FileTextIcon,
  docx: FileTextIcon,
  pages: FileTextIcon,
  odt: FileTextIcon,
  rtf: FileTextIcon,
  txt: FileTextIcon,
  md: FileTextIcon,
  json: FileCodeIcon,
  html: FileCodeIcon,
  svg: FileImageIcon,
};

// fileGlyph is the icon of a file to download, by its name, else its type.
export function fileGlyph(name: string, mediaType: string): typeof File01Icon {
  const ext = name.includes(".") ? name.slice(name.lastIndexOf(".") + 1).toLowerCase() : "";
  const known = byExtension[ext];
  if (known) return known;
  const kind = mediaType.split("/")[0];
  if (kind === "image") return FileImageIcon;
  if (kind === "video") return FileVideoIcon;
  if (kind === "audio") return FileAudioIcon;
  if (kind === "text") return FileTextIcon;
  return File01Icon;
}
