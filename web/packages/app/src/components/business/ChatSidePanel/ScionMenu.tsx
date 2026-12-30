import { Fragment } from "react";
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
  compact = false,
  t,
  onOpenInPanel,
}: {
  repo: string;
  compact?: boolean;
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
          size={compact ? "sm" : "lg"}
          variant={compact ? "tertiaryGray" : "secondaryGray"}
          className={compact ? styles.shortcut : styles.scionTrigger}
          aria-label={t("scionWorkspaceMenu")}
          title={t("scionWorkspaceMenu")}
        >
          {compact ? (
            <>
              <BookMarked size={16} aria-hidden="true" />
              <span className={styles.shortcutLabel}>{t("scionRepoShortcut")}</span>
            </>
          ) : (
            <>
              <img src="icons/csgscion.svg" width={20} height={19} alt="" />
              <span className={styles.scionName}>Scion</span>
            </>
          )}
          <ChevronDown size={13} aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" sideOffset={6} className={styles.scionMenu} data-room-links={compact}>
        <DropdownMenuLabel className={styles.scionRepo} title={repo}>
          {repo}
        </DropdownMenuLabel>
        <DropdownMenuSeparator />
        {links.map(({ path, label, Icon }) => {
          // Reviews have their own room shortcut and a link to Scion in the panel header.
          if (compact && path === "/reviews") return null;
          const href = repositoryURL + path;
          const content = (
            <>
              <Icon size={16} aria-hidden="true" />
              <span>{label}</span>
            </>
          );
          return (
            <Fragment key={path}>
              {compact && (path === "/issues?view=board" || path === "/refs") && <DropdownMenuSeparator />}
              {onOpenInPanel ? (
                <DropdownMenuItem className={styles.scionLink} onSelect={() => onOpenInPanel(href)}>
                  {content}
                </DropdownMenuItem>
              ) : (
                <DropdownMenuItem asChild className={styles.scionLink}>
                  <a href={href} target="_blank" rel="noopener noreferrer">
                    {content}
                    <ExternalLink size={13} aria-hidden="true" />
                  </a>
                </DropdownMenuItem>
              )}
            </Fragment>
          );
        })}
      </DropdownMenuContent>
    </DropdownMenuRoot>
  );
}
