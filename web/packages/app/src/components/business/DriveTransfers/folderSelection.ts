// FileList omits empty folders. Keep them as explicit upload items so the
// transfer queue can retry or cancel them like the other items in the batch.
export type UploadItem = File | { directory: true; name: string; webkitRelativePath: string; size: 0 };

type Directory = FileSystemDirectoryHandle & {
  values(): AsyncIterable<FileSystemFileHandle | Directory>;
};
type Picker = Window & { showDirectoryPicker?: () => Promise<Directory> };

export function relativeFile(file: File, relative: string) {
  const item = new File([file], file.name, { type: file.type, lastModified: file.lastModified });
  return Object.defineProperty(item, "webkitRelativePath", { value: relative });
}

export async function pickUploadFolder(): Promise<UploadItem[] | undefined> {
  const picker = window as Picker;
  if (!picker.showDirectoryPicker) return undefined;
  const root = await picker.showDirectoryPicker();
  const items: UploadItem[] = [];
  async function visit(dir: Directory, path: string) {
    let empty = true;
    for await (const child of dir.values()) {
      empty = false;
      const relative = path + "/" + child.name;
      if (child.kind === "directory") await visit(child, relative);
      else items.push(relativeFile(await child.getFile(), relative));
    }
    if (empty) items.push({ directory: true, name: dir.name, webkitRelativePath: path, size: 0 });
  }
  await visit(root, root.name);
  return items;
}
