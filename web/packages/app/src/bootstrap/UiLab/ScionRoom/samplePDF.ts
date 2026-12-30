// Local sample receipt. Offsets are byte offsets because the stream is ASCII.
export function samplePDF() {
  const body =
    "BT /F1 23 Tf 48 745 Td (Travel expense receipt) Tj /F1 13 Tf 0 -48 Td (Reference: BX-1207) Tj 0 -26 Td (Amount: CNY 6,800.00) Tj 0 -26 Td (December 2026    /    Sample only) Tj ET";
  const objects = [
    "<< /Type /Catalog /Pages 2 0 R >>",
    "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
    "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
    "<< /Length " + body.length + " >>\nstream\n" + body + "\nendstream",
    "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
  ];
  let doc = "%PDF-1.4\n";
  let index = "xref\n0 6\n0000000000 65535 f \n";
  objects.forEach((obj, i) => {
    index += String(doc.length).padStart(10, "0") + " 00000 n \n";
    doc += i + 1 + " 0 obj\n" + obj + "\nendobj\n";
  });
  doc += index + "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n" + doc.length + "\n%%EOF";
  return new File([doc], "差旅报销凭证-BX1207.pdf", { type: "application/pdf" });
}
