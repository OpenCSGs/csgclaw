import "csgclaw-ui/styles.css";
import { createRoot } from "react-dom/client";
import { UiLab } from "./UiLab";
import "@/shared/styles/globals.css";

const root = createRoot(document.getElementById("root")!);
if (new URLSearchParams(location.search).get("design") === "scion-426") {
  void import("./ScionRoom").then(({ ScionRoom }) => root.render(<ScionRoom />));
} else root.render(<UiLab />);
