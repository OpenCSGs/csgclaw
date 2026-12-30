import { render } from "@testing-library/react";
import { FileTypeIcon, FolderIcon } from "@/components/business/FileTypeIcon";

describe("FileTypeIcon", () => {
  it.each([
    ["README.md", "text", "file-text"],
    ["folder/report.PDF", "document", "file-text"],
    ["table.xlsx", "spreadsheet", "file-spreadsheet"],
    ["deck.pptx", "presentation", "presentation"],
    ["photo.png", "image", "file-image"],
    ["video.mp4", "video", "file-play"],
    ["music.mp3", "audio", "file-headphone"],
    ["archive.tar.gz", "archive", "file-archive"],
    ["C:\\folder\\index.js", "code", "file-code"],
    ["unknown.bin", "file", "file"],
    ["no-extension", "file", "file"],
    ["file.constructor", "file", "file"],
  ])("uses a decorative Lucide glyph for %s", (name, kind, glyph) => {
    const { container } = render(<FileTypeIcon name={name} />);
    expect(container.firstElementChild).toHaveAttribute("aria-hidden", "true");
    expect(container.firstElementChild).toHaveAttribute("data-kind", kind);
    expect(container.querySelector("svg")).toHaveClass("lucide-" + glyph);
    expect(container.querySelector("img")).toBeNull();
  });

  it("falls back to media type and prioritizes a folder over both filename and media type", () => {
    const { container, rerender } = render(<FileTypeIcon name="download" mediaType="IMAGE/PNG" />);
    expect(container.firstElementChild).toHaveAttribute("data-kind", "image");
    rerender(<FileTypeIcon name="photo.png" mediaType="image/png" isFolder />);
    expect(container.querySelector("svg")).toHaveClass("lucide-folder");
    rerender(<FolderIcon size={16} />);
    expect(container.querySelector("svg")).toHaveAttribute("width", "16");
  });
});
