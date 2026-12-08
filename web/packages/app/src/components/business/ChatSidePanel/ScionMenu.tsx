import { BookMarked, ChevronDown, CircleDot, ExternalLink, GitBranch, GitPullRequest, Workflow } from "lucide-react";
import {
  Button,
  DropdownMenuRoot,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuLabel,
} from "@/components/ui";
import { scionURL } from "@/models/scion";
import type { TranslateFn } from "@/models/conversations";
import styles from "./ChatSidePanel.module.css";

export function ScionMenu({ repo, t }: { repo: string; t: TranslateFn }) {
  const url = scionURL(repo);
  const links = [
    { path: "", label: t("scionHome"), Icon: BookMarked },
    { path: "/issues", label: t("scionIssues"), Icon: CircleDot },
    { path: "/reviews", label: t("scionReviews"), Icon: GitPullRequest },
    { path: "/refs", label: t("scionBranches"), Icon: GitBranch },
    { path: "/pipelines", label: t("scionPipelines"), Icon: Workflow },
  ];
  return (
    <DropdownMenuRoot>
      <DropdownMenuTrigger asChild>
        <Button
          size="lg"
          variant="secondaryGray"
          className={styles.scionTrigger}
          aria-label={t("scionOpenMenu")}
          title={t("scionOpenMenu")}
        >
          <img src="icons/csgscion.svg" width={20} height={19} alt="" />
          <span className={styles.scionName}>Scion</span>
          <ChevronDown size={13} aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" sideOffset={6} className={styles.scionMenu}>
        <DropdownMenuLabel className={styles.scionRepo} title={repo}>
          {repo}
        </DropdownMenuLabel>
        <DropdownMenuSeparator />
        {links.map(({ path, label, Icon }) => (
          <DropdownMenuItem key={path} asChild>
            <a className={styles.scionLink} href={url + path} target="_blank" rel="noreferrer">
              <Icon size={16} />
              <span>{label}</span>
              <ExternalLink size={13} />
            </a>
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenuRoot>
  );
}
