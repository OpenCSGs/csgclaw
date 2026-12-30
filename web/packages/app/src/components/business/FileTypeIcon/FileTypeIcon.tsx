import {
  File,
  FileArchive,
  FileAudio,
  FileCode,
  FileImage,
  FileSpreadsheet,
  FileText,
  FileVideo,
  Folder,
  Presentation,
} from "lucide-react";
import styles from "./FileTypeIcon.module.css";

type FileKind =
  | "text"
  | "document"
  | "spreadsheet"
  | "presentation"
  | "image"
  | "video"
  | "audio"
  | "archive"
  | "code"
  | "file";

const extensionKinds: Record<string, FileKind> = {
  txt: "text",
  md: "text",
  markdown: "text",
  rtf: "text",
  doc: "document",
  docx: "document",
  odt: "document",
  pdf: "document",
  pages: "document",
  csv: "spreadsheet",
  xls: "spreadsheet",
  xlsx: "spreadsheet",
  ods: "spreadsheet",
  numbers: "spreadsheet",
  ppt: "presentation",
  pptx: "presentation",
  key: "presentation",
  png: "image",
  jpg: "image",
  jpeg: "image",
  gif: "image",
  webp: "image",
  svg: "image",
  bmp: "image",
  tif: "image",
  tiff: "image",
  psd: "image",
  ai: "image",
  fig: "image",
  mp4: "video",
  mov: "video",
  m4v: "video",
  webm: "video",
  mkv: "video",
  avi: "video",
  mpeg: "video",
  mpg: "video",
  flv: "video",
  wmv: "video",
  mp3: "audio",
  wav: "audio",
  aac: "audio",
  ogg: "audio",
  flac: "audio",
  m4a: "audio",
  zip: "archive",
  rar: "archive",
  "7z": "archive",
  tar: "archive",
  gz: "archive",
  dmg: "archive",
  exe: "archive",
  js: "code",
  mjs: "code",
  cjs: "code",
  jsx: "code",
  ts: "code",
  tsx: "code",
  json: "code",
  html: "code",
  htm: "code",
  css: "code",
  sql: "code",
  xml: "code",
  rss: "code",
  java: "code",
  py: "code",
  go: "code",
  rs: "code",
  c: "code",
  h: "code",
  cpp: "code",
  sh: "code",
  yaml: "code",
  yml: "code",
  cc: "code",
  hpp: "code",
  vue: "code",
  bash: "code",
  zsh: "code",
  toml: "code",
  ini: "code",
  conf: "code",
  env: "code",
  log: "code",
  oga: "audio",
  wma: "audio",
  opus: "audio",
  xlt: "spreadsheet",
  xltx: "spreadsheet",
  "3gp": "video",
  aep: "video",
  indd: "image",
};

const kindIcons: Record<FileKind, typeof File> = {
  text: FileText,
  document: FileText,
  spreadsheet: FileSpreadsheet,
  presentation: Presentation,
  image: FileImage,
  video: FileVideo,
  audio: FileAudio,
  archive: FileArchive,
  code: FileCode,
  file: File,
};

function resolveKind(name: string, mediaType: string): FileKind {
  const filename = name.replaceAll("\\", "/").split("/").pop() ?? "";
  const extension = filename.includes(".") ? filename.slice(filename.lastIndexOf(".") + 1).toLowerCase() : "";
  if (Object.hasOwn(extensionKinds, extension)) return extensionKinds[extension];
  const type = mediaType.toLowerCase();
  if (type.startsWith("image/")) return "image";
  if (type.startsWith("video/")) return "video";
  if (type.startsWith("audio/")) return "audio";
  if (/spreadsheet|excel/.test(type)) return "spreadsheet";
  if (/presentation|powerpoint/.test(type)) return "presentation";
  if (/word|document|pdf/.test(type)) return "document";
  if (/zip|compressed/.test(type)) return "archive";
  if (/javascript|typescript|json|xml|sql/.test(type)) return "code";
  if (type.startsWith("text/")) return "text";
  return "file";
}

export function FileTypeIcon({
  name = "",
  mediaType = "",
  isFolder = false,
}: {
  name?: string;
  mediaType?: string;
  isFolder?: boolean;
}) {
  if (isFolder) {
    return (
      <span className={`${styles.icon} ${styles.folder}`} aria-hidden="true">
        <Folder size={20} />
      </span>
    );
  }
  const kind = resolveKind(name, mediaType);
  const Icon = kindIcons[kind];
  return (
    <span className={styles.icon} data-kind={kind} aria-hidden="true">
      <Icon size={20} />
    </span>
  );
}
