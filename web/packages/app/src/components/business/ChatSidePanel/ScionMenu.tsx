import {
  BookMarked,
  ChevronDown,
  Columns3,
  ExternalLink,
  GitBranch,
  GitPullRequest,
  Workflow,
  ListTree,
  Network,
  PanelsTopLeft,
} from "lucide-react";
import {
  Button,
  DropdownMenuRoot,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuLabel,
} from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { scionURL } from "@/models/scion";
import styles from "./ChatSidePanel.module.css";

export function ScionMenu({
  repo,
  t,
  onOpenInPanel,
}: {
  repo: string;
  t: TranslateFn;
  onOpenInPanel?: (url: string) => void;
}) {
  const repositoryURL = scionURL(repo);
  const links = [
    { path: "", label: t("scionHome"), Icon: BookMarked },
    { path: "/issues?view=board", label: t("scionIssueBoard"), Icon: Columns3 },
    { path: "/issues?view=epics", label: t("scionIssueEpics"), Icon: ListTree },
    { path: "/issues?view=graph", label: t("scionIssueGraph"), Icon: Network },
    { path: "/issues/workbench", label: t("scionIssueWorkbench"), Icon: PanelsTopLeft },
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
          aria-label={t("scionWorkspaceMenu")}
          title={t("scionWorkspaceMenu")}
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
        {links.map(({ path, label, Icon }) => {
          const href = repositoryURL + path;
          const content = (
            <>
              <Icon size={16} aria-hidden="true" />
              <span>{label}</span>
            </>
          );
          return onOpenInPanel ? (
            <DropdownMenuItem key={path} className={styles.scionLink} onSelect={() => onOpenInPanel(href)}>
              {content}
            </DropdownMenuItem>
          ) : (
            <DropdownMenuItem key={path} asChild className={styles.scionLink}>
              <a href={href} target="_blank" rel="noopener noreferrer">
                {content}
                <ExternalLink size={13} aria-hidden="true" />
              </a>
            </DropdownMenuItem>
          );
        })}
      </DropdownMenuContent>
    </DropdownMenuRoot>
  );
}
