/*! Derived from CSGClaw. Modified for standalone csgclaw-ui distribution. */
import styles from "./DropdownMenu.module.css";
import { DropdownMenu as RadixDropdownMenu } from "radix-ui";
import { forwardRef } from "react";
import type { ComponentPropsWithoutRef, ComponentRef } from "react";
import { classNames } from "../../lib/classNames.js";

export type DropdownMenuRootProps = ComponentPropsWithoutRef<
  typeof RadixDropdownMenu.Root
>;

export function DropdownMenuRoot(props: DropdownMenuRootProps) {
  return <RadixDropdownMenu.Root {...props} />;
}

export type DropdownMenuTriggerProps = ComponentPropsWithoutRef<
  typeof RadixDropdownMenu.Trigger
>;

export const DropdownMenuTrigger = forwardRef<
  ComponentRef<typeof RadixDropdownMenu.Trigger>,
  DropdownMenuTriggerProps
>(function DropdownMenuTrigger(props, ref) {
  return <RadixDropdownMenu.Trigger ref={ref} {...props} />;
});

export type DropdownMenuContentProps = ComponentPropsWithoutRef<
  typeof RadixDropdownMenu.Content
> & {
  portalContainer?: ComponentPropsWithoutRef<
    typeof RadixDropdownMenu.Portal
  >["container"];
  size?: "sm" | "md";
};

export const DropdownMenuContent = forwardRef<
  ComponentRef<typeof RadixDropdownMenu.Content>,
  DropdownMenuContentProps
>(function DropdownMenuContent(
  {
    align = "end",
    children,
    className,
    portalContainer,
    sideOffset = 8,
    size = "md",
    ...props
  },
  ref,
) {
  return (
    <RadixDropdownMenu.Portal container={portalContainer}>
      <RadixDropdownMenu.Content
        ref={ref}
        align={align}
        className={classNames(styles["csg-dropdown-menu-content"], className)}
        data-size={size}
        collisionPadding={12}
        sideOffset={sideOffset}
        {...props}
      >
        {children}
      </RadixDropdownMenu.Content>
    </RadixDropdownMenu.Portal>
  );
});

export const DropdownMenuLabel = forwardRef<
  ComponentRef<typeof RadixDropdownMenu.Label>,
  ComponentPropsWithoutRef<typeof RadixDropdownMenu.Label>
>(function DropdownMenuLabel({ className, ...props }, ref) {
  return (
    <RadixDropdownMenu.Label
      ref={ref}
      className={classNames(styles["csg-dropdown-menu-label"], className)}
      {...props}
    />
  );
});

export type DropdownMenuItemTone = "default" | "warning" | "danger";

export type DropdownMenuItemProps = ComponentPropsWithoutRef<
  typeof RadixDropdownMenu.Item
> & {
  danger?: boolean;
  tone?: DropdownMenuItemTone;
};

export const DropdownMenuItem = forwardRef<
  ComponentRef<typeof RadixDropdownMenu.Item>,
  DropdownMenuItemProps
>(function DropdownMenuItem(
  { className, danger = false, tone, ...props },
  ref,
) {
  const itemTone = tone ?? (danger ? "danger" : "default");

  return (
    <RadixDropdownMenu.Item
      ref={ref}
      className={classNames(
        styles["csg-dropdown-menu-item"],
        itemTone !== "default" && styles[itemTone],
        className,
      )}
      {...props}
    />
  );
});

export type DropdownMenuCheckboxItemProps = ComponentPropsWithoutRef<
  typeof RadixDropdownMenu.CheckboxItem
>;

export const DropdownMenuCheckboxItem = forwardRef<
  ComponentRef<typeof RadixDropdownMenu.CheckboxItem>,
  DropdownMenuCheckboxItemProps
>(function DropdownMenuCheckboxItem({ children, className, ...props }, ref) {
  return (
    <RadixDropdownMenu.CheckboxItem
      ref={ref}
      className={classNames(styles["csg-dropdown-menu-item"], className)}
      {...props}
    >
      <span
        className={styles["csg-dropdown-menu-item-indicator"]}
        aria-hidden="true"
      >
        <RadixDropdownMenu.ItemIndicator>✓</RadixDropdownMenu.ItemIndicator>
      </span>
      {children}
    </RadixDropdownMenu.CheckboxItem>
  );
});

export type DropdownMenuSeparatorProps = ComponentPropsWithoutRef<
  typeof RadixDropdownMenu.Separator
>;

export const DropdownMenuSeparator = forwardRef<
  ComponentRef<typeof RadixDropdownMenu.Separator>,
  DropdownMenuSeparatorProps
>(function DropdownMenuSeparator({ className, ...props }, ref) {
  return (
    <RadixDropdownMenu.Separator
      ref={ref}
      className={classNames(styles["csg-dropdown-menu-separator"], className)}
      {...props}
    />
  );
});

export const DropdownMenuSub = RadixDropdownMenu.Sub;

export function DropdownMenuSubTrigger({
  className,
  ...props
}: ComponentPropsWithoutRef<typeof RadixDropdownMenu.SubTrigger>) {
  return (
    <RadixDropdownMenu.SubTrigger
      className={classNames(styles["csg-dropdown-menu-item"], className)}
      {...props}
    />
  );
}

export function DropdownMenuSubContent({
  className,
  sideOffset = 6,
  ...props
}: ComponentPropsWithoutRef<typeof RadixDropdownMenu.SubContent>) {
  return (
    <RadixDropdownMenu.Portal>
      <RadixDropdownMenu.SubContent
        className={classNames(styles["csg-dropdown-menu-content"], className)}
        data-size="sm"
        collisionPadding={12}
        sideOffset={sideOffset}
        {...props}
      />
    </RadixDropdownMenu.Portal>
  );
}
