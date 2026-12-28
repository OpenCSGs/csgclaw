/*! Derived from CSGClaw. Modified for standalone csgclaw-ui distribution. */
import selectionStyles from "../Select/Select.module.css";
import styles from "./Combobox.module.css";
import { Check, ChevronDown, Search } from "lucide-react";
import {
  Fragment,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import type {
  ButtonHTMLAttributes,
  KeyboardEvent,
  ReactElement,
  ReactNode,
  RefObject,
} from "react";
import {
  PopoverContent,
  PopoverRoot,
  PopoverTrigger,
} from "../Popover/index.js";
import type { PopoverContentProps } from "../Popover/index.js";
import { Tooltip } from "../Tooltip/index.js";
import { TextInput } from "../FormControls/index.js";
import {
  FieldContext,
  useFieldControlProps,
} from "../FormControls/fieldContext.js";
import { classNames, legacyClassName } from "../../lib/classNames.js";
import { nextFocusTarget, tabTargets } from "./focus.js";

export type ComboboxOption = {
  value: string;
  label: ReactNode;
  textValue?: string;
  description?: ReactNode;
  tooltip?: string;
  disabled?: boolean;
  separatorAfter?: boolean;
  group?: string;
  groupKey?: string;
  groupMeta?: ReactNode;
  groupDescription?: string;
  alwaysVisible?: boolean;
  action?: boolean;
};

export type ComboboxProps = {
  options: readonly ComboboxOption[];
  footer?: ReactNode;
  tabIntoFooter?: boolean;
  value?: string;
  defaultValue?: string;
  onValueChange?: (value: string) => void;
  open?: boolean;
  defaultOpen?: boolean;
  onOpenChange?: (open: boolean) => void;
  onGroupVisible?: (groupKey: string) => void;
  onSearchChange?: (query: string) => void;
  disabled?: boolean;
  required?: boolean;
  name?: string;
  placeholder?: ReactNode;
  selectedLabel?: ReactNode;
  searchPlaceholder: string;
  emptyLabel?: ReactNode;
  loading?: boolean;
  loadingLabel?: ReactNode;
  size?: "sm" | "md";
  triggerClassName?: string;
  triggerRef?: RefObject<HTMLButtonElement | null>;
  triggerTooltip?: ReactNode;
  triggerProps?: Omit<
    ButtonHTMLAttributes<HTMLButtonElement>,
    "children" | "className"
  >;
  contentClassName?: string;
  contentProps?: Omit<PopoverContentProps, "children" | "className">;
};

function ComboboxOptionTooltip({
  children,
  content,
  disabled,
  keyboardActive,
  onEscape,
}: {
  children: ReactElement;
  content: string;
  disabled?: boolean;
  keyboardActive: boolean;
  onEscape: () => void;
}) {
  const [hovered, setHovered] = useState(false);
  return (
    <Tooltip
      content={content}
      open={keyboardActive || hovered}
      onOpenChange={setHovered}
      disableHoverableContent
      contentProps={{
        side: disabled ? "top" : "right",
        onEscapeKeyDown: onEscape,
      }}
    >
      {children}
    </Tooltip>
  );
}

function searchText(option: ComboboxOption): string {
  return (
    option.textValue ??
    (typeof option.label === "string" || typeof option.label === "number"
      ? String(option.label)
      : option.value)
  );
}

export function Combobox({
  options,
  footer,
  tabIntoFooter = false,
  value,
  defaultValue = "",
  onValueChange,
  open,
  defaultOpen = false,
  onOpenChange,
  onGroupVisible,
  onSearchChange,
  disabled = false,
  required = false,
  name,
  placeholder,
  selectedLabel,
  searchPlaceholder,
  emptyLabel,
  loading = false,
  loadingLabel,
  size = "md",
  triggerClassName,
  triggerRef: providedTriggerRef,
  triggerProps = {},
  triggerTooltip,
  contentClassName,
  contentProps,
}: ComboboxProps) {
  const [internalValue, setInternalValue] = useState(defaultValue);
  const [internalOpen, setInternalOpen] = useState(defaultOpen);
  const [query, setQuery] = useState("");
  const [lockedSide, setLockedSide] = useState<"top" | "bottom" | null>(null);
  const [highlightedValue, setHighlightedValue] = useState<string | null>(null);
  const internalTriggerRef = useRef<HTMLButtonElement>(null);
  const triggerRef = providedTriggerRef ?? internalTriggerRef;
  const [inDialog, setInDialog] = useState(false);
  const attachTrigger = useCallback(
    (node: HTMLButtonElement | null) => {
      triggerRef.current = node;
      if (node) setInDialog(Boolean(node.closest('[role="dialog"]')));
    },
    [triggerRef],
  );
  const inputRef = useRef<HTMLInputElement>(null);
  const [optionsNode, setOptionsNode] = useState<HTMLDivElement | null>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const footerRef = useRef<HTMLDivElement>(null);
  const composing = useRef(false);
  const restoreFocus = useRef(true);
  const tabTarget = useRef<HTMLElement | null>(null);
  const listId = useId();
  const selectedValue = value ?? internalValue;
  const isOpen = !disabled && (open ?? internalOpen);
  const selected = options.find((option) => option.value === selectedValue);
  const fieldProps = useFieldControlProps(triggerProps);
  const filtered = useMemo(() => {
    const normalized = query.trim().toLocaleLowerCase();
    return normalized
      ? options.filter(
          (option) =>
            option.alwaysVisible ||
            (option.value !== "" &&
              searchText(option).toLocaleLowerCase().includes(normalized)),
        )
      : options;
  }, [options, query]);
  const groups = useMemo(() => {
    const result: {
      name?: string;
      key?: string;
      items: { option: ComboboxOption; index: number }[];
    }[] = [];
    filtered.forEach((option, index) => {
      const name = option.group?.trim() || undefined;
      const key = name ? (option.groupKey ?? name) : undefined;
      const previous = result.at(-1);
      if (!previous || previous.name !== name || previous.key !== key)
        result.push({ name, key, items: [] });
      result.at(-1)?.items.push({ option, index });
    });
    return result;
  }, [filtered]);
  const enabled = loading ? [] : filtered.filter((option) => !option.disabled);
  const highlightedGroupRef = useRef<string | undefined>(undefined);
  const groupKeyOf = (option: ComboboxOption | undefined) =>
    option?.group ? (option.groupKey ?? option.group) : undefined;
  const highlightedOption = enabled.find(
    (option) => option.value === highlightedValue,
  );
  const activeValue = highlightedOption
    ? highlightedValue
    : (enabled.find(
        (option) =>
          highlightedGroupRef.current !== undefined &&
          groupKeyOf(option) === highlightedGroupRef.current,
      )?.value ??
      enabled[0]?.value ??
      null);
  const activeIndex = filtered.findIndex(
    (option) => option.value === activeValue,
  );
  const [keyboardHighlight, setKeyboardHighlight] = useState(false);
  const activeId = activeIndex >= 0 ? `${listId}-${activeIndex}` : undefined;
  const groupKeySignature = groups
    .map((group) => group.key ?? "")
    .join("\u0000");

  function changeOpen(next: boolean) {
    if (disabled && next) return;
    setInternalOpen(next);
    setLockedSide(null);
    setKeyboardHighlight(false);
    if (next) {
      setQuery("");
      const initialValue = selected?.disabled ? null : selectedValue;
      setHighlightedValue(initialValue);
      highlightedGroupRef.current = groupKeyOf(
        options.find((option) => option.value === initialValue),
      );
      restoreFocus.current = true;
      tabTarget.current = null;
    } else {
      highlightedGroupRef.current = undefined;
    }
    onOpenChange?.(next);
  }

  function leaveWithTab(event: KeyboardEvent<HTMLElement>) {
    restoreFocus.current = false;
    tabTarget.current = triggerRef.current
      ? nextFocusTarget(triggerRef.current, contentRef.current, event.shiftKey)
      : null;
    if (tabTarget.current) event.preventDefault();
    changeOpen(false);
  }

  function commit(option: ComboboxOption) {
    if (disabled || loading || option.disabled) return;
    if (option.action) {
      onValueChange?.(option.value);
      return;
    }
    setInternalValue(option.value);
    onValueChange?.(option.value);
    changeOpen(false);
  }

  function moveHighlight(offset: number) {
    if (!enabled.length) return;
    const index = enabled.findIndex((option) => option.value === activeValue);
    const next = enabled[(index + offset + enabled.length) % enabled.length];
    setHighlightedValue(next.value);
    highlightedGroupRef.current = groupKeyOf(next);
  }

  useEffect(() => {
    if (isOpen && activeId)
      document.getElementById(activeId)?.scrollIntoView({ block: "nearest" });
  }, [activeId, isOpen]);

  useEffect(() => {
    if (!isOpen || !onGroupVisible || !optionsNode) return;
    const root = optionsNode;
    const groupNodes = Array.from(
      root.querySelectorAll<HTMLElement>("[data-combobox-group-key]"),
    );
    if (!groupNodes.length) return;
    if (typeof IntersectionObserver === "undefined") {
      for (const node of groupNodes) {
        const key = node.dataset.comboboxGroupKey;
        if (key) onGroupVisible(key);
      }
      return;
    }
    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (!entry.isIntersecting) continue;
          const key = (entry.target as HTMLElement).dataset.comboboxGroupKey;
          if (key) onGroupVisible(key);
        }
      },
      { root, threshold: 0.01 },
    );
    for (const node of groupNodes) observer.observe(node);
    return () => observer.disconnect();
  }, [groupKeySignature, isOpen, onGroupVisible, optionsNode]);

  useEffect(() => {
    if (!isOpen || lockedSide) return;
    const frame = requestAnimationFrame(() => {
      const side = contentRef.current?.dataset.side;
      if (side === "top" || side === "bottom") setLockedSide(side);
    });
    return () => cancelAnimationFrame(frame);
  }, [isOpen, lockedSide]);

  const trigger = (
    <PopoverTrigger asChild>
      <button
        data-csg-control="combobox"
        {...fieldProps}
        ref={attachTrigger}
        type="button"
        className={classNames(
          classNames(
            selectionStyles["csg-select-trigger"],
            legacyClassName("csg-select-trigger"),
          ),
          selectionStyles[`csg-select-trigger-${size}`],
          triggerClassName,
        )}
        disabled={disabled}
        role="combobox"
        aria-haspopup="listbox"
        aria-controls={isOpen ? listId : undefined}
        aria-expanded={isOpen}
        aria-hidden={isOpen || undefined}
        aria-required={required || fieldProps["aria-required"]}
        data-placeholder={!selected && !selectedValue ? "" : undefined}
        onKeyDown={(event) => {
          triggerProps.onKeyDown?.(event);
          if (event.defaultPrevented) return;
          if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            changeOpen(true);
            if (event.key === "ArrowUp") {
              const last = enabled.at(-1);
              setHighlightedValue(last?.value ?? null);
              highlightedGroupRef.current = groupKeyOf(last);
            }
          }
        }}
      >
        <span
          className={classNames(
            selectionStyles["csg-select-value"],
            legacyClassName("csg-select-value"),
          )}
        >
          {selectedLabel ?? selected?.label ?? (selectedValue || placeholder)}
        </span>
        <ChevronDown
          className={classNames(
            selectionStyles["csg-select-chevron"],
            legacyClassName("csg-select-chevron"),
          )}
          aria-hidden="true"
          size={16}
        />
      </button>
    </PopoverTrigger>
  );

  return (
    <PopoverRoot open={isOpen} onOpenChange={changeOpen} modal={inDialog}>
      <Tooltip content={triggerTooltip} contentProps={{ side: "top" }}>
        {trigger}
      </Tooltip>
      {name || required ? (
        <select
          data-csg-control="native-select"
          className={styles["csg-combobox-native"]}
          tabIndex={-1}
          aria-hidden="true"
          name={name}
          value={selectedValue}
          required={required}
          disabled={disabled}
          onChange={(event) => {
            const option = options.find(
              (item) => item.value === event.target.value,
            );
            if (option) commit(option);
          }}
          onInvalid={(event) => {
            event.preventDefault();
            triggerRef.current?.focus();
          }}
        >
          {!options.some((option) => option.value === "") ? (
            <option value="" />
          ) : null}
          {selectedValue && !selected ? (
            <option value={selectedValue}>{selectedValue}</option>
          ) : null}
          {options.map((option) => (
            <option
              key={option.value}
              value={option.value}
              disabled={option.disabled || option.action}
            >
              {searchText(option)}
            </option>
          ))}
        </select>
      ) : null}
      <PopoverContent
        {...contentProps}
        side={lockedSide ?? contentProps?.side ?? "bottom"}
        collisionPadding={contentProps?.collisionPadding ?? 12}
        ref={contentRef}
        role="presentation"
        portalContainer={contentProps?.portalContainer}
        className={classNames(styles["csg-combobox-content"], contentClassName)}
        onOpenAutoFocus={(event) => {
          contentProps?.onOpenAutoFocus?.(event);
          if (event.defaultPrevented) return;
          event.preventDefault();
          inputRef.current?.focus();
        }}
        onCloseAutoFocus={(event) => {
          contentProps?.onCloseAutoFocus?.(event);
          if (event.defaultPrevented) return;
          event.preventDefault();
          if (tabTarget.current?.isConnected) tabTarget.current.focus();
          else if (restoreFocus.current) triggerRef.current?.focus();
          tabTarget.current = null;
        }}
        onEscapeKeyDown={(event) => {
          contentProps?.onEscapeKeyDown?.(event);
          if (!event.defaultPrevented) {
            event.preventDefault();
            changeOpen(false);
          }
        }}
        onInteractOutside={(event) => {
          contentProps?.onInteractOutside?.(event);
          if (!event.defaultPrevented) restoreFocus.current = false;
        }}
      >
        <div
          className={styles["csg-combobox-search"]}
          data-invalid={fieldProps["aria-invalid"] || undefined}
        >
          <Search size={15} aria-hidden="true" />
          <FieldContext.Provider value={null}>
            <TextInput
              ref={inputRef}
              id={`${listId}-search`}
              variant="plain"
              role="combobox"
              aria-label={searchPlaceholder}
              aria-labelledby={undefined}
              aria-expanded="true"
              aria-autocomplete="list"
              aria-controls={listId}
              aria-describedby={fieldProps["aria-describedby"]}
              aria-invalid={fieldProps["aria-invalid"]}
              aria-required={required || fieldProps["aria-required"]}
              aria-activedescendant={activeId}
              autoComplete="off"
              placeholder={searchPlaceholder}
              value={query}
              onChange={(event) => {
                const nextQuery = event.currentTarget.value;
                setKeyboardHighlight(false);
                setQuery(nextQuery);
                onSearchChange?.(nextQuery);
                setHighlightedValue(null);
                highlightedGroupRef.current = undefined;
              }}
              onCompositionStart={() => {
                composing.current = true;
              }}
              onCompositionEnd={() => {
                composing.current = false;
              }}
              onKeyDownCapture={(event) => {
                if (
                  event.key !== "Tab" ||
                  event.shiftKey ||
                  composing.current ||
                  event.nativeEvent.isComposing ||
                  event.keyCode === 229 ||
                  !footerRef.current
                ) {
                  return;
                }
                const first = tabTargets(footerRef.current)[0];
                if (!first) return;
                // Handle this before the popover's focus scope checks the last control.
                event.stopPropagation();
                event.preventDefault();
                first.focus();
              }}
              onKeyDown={(event) => {
                if (
                  composing.current ||
                  event.nativeEvent.isComposing ||
                  event.keyCode === 229
                )
                  return;
                if (event.key === "ArrowDown" || event.key === "ArrowUp") {
                  event.preventDefault();
                  event.stopPropagation();
                  setKeyboardHighlight(true);
                  moveHighlight(event.key === "ArrowDown" ? 1 : -1);
                } else if (event.key === "Enter") {
                  event.preventDefault();
                  event.stopPropagation();
                  const option = enabled.find(
                    (item) => item.value === activeValue,
                  );
                  if (option) commit(option);
                } else if (event.key === "Tab") {
                  leaveWithTab(event);
                }
              }}
            />
          </FieldContext.Provider>
        </div>
        <div
          ref={setOptionsNode}
          className={styles["csg-combobox-options"]}
          role="listbox"
          id={listId}
          aria-label={triggerProps["aria-label"] ?? searchPlaceholder}
          aria-busy={loading}
        >
          {loading ? (
            <div className={selectionStyles["csg-select-empty"]} role="status">
              {loadingLabel}
            </div>
          ) : filtered.length ? (
            groups.map((group, groupIndex) => (
              <div
                key={`${group.key ?? "ungrouped"}-${groupIndex}`}
                role={group.name ? "group" : "presentation"}
                aria-label={group.name}
                aria-describedby={
                  group.name && group.items[0]?.option.groupDescription
                    ? `${listId}-group-${groupIndex}-description`
                    : undefined
                }
                data-combobox-group-key={group.key}
                className={styles["csg-combobox-group"]}
              >
                {group.name ? (
                  <div className={styles["csg-combobox-group-title"]}>
                    <span
                      className={styles["csg-combobox-group-name"]}
                      aria-hidden="true"
                    >
                      {group.name}
                    </span>
                    {group.items[0]?.option.groupMeta}
                  </div>
                ) : null}
                {group.name && group.items[0]?.option.groupDescription ? (
                  <div
                    id={`${listId}-group-${groupIndex}-description`}
                    className={styles["csg-combobox-group-description"]}
                  >
                    {group.items[0].option.groupDescription}
                  </div>
                ) : null}
                {group.items.map(({ option, index }) => {
                  const optionId = `${listId}-${index}`;
                  const row = (
                    <div
                      id={optionId}
                      aria-describedby={
                        option.tooltip ? `${optionId}-hint` : undefined
                      }
                      role="option"
                      aria-selected={option.value === selectedValue}
                      aria-disabled={option.disabled || undefined}
                      data-highlighted={
                        option.value === activeValue ? "" : undefined
                      }
                      data-disabled={option.disabled ? "" : undefined}
                      className={selectionStyles["csg-select-item"]}
                      onPointerMove={() => {
                        setKeyboardHighlight(false);
                        if (!option.disabled) {
                          setHighlightedValue(option.value);
                          highlightedGroupRef.current = groupKeyOf(option);
                        }
                      }}
                      onPointerDown={(event) => event.preventDefault()}
                      onClick={() => commit(option)}
                    >
                      {option.value === selectedValue ? (
                        <Check
                          className={
                            selectionStyles["csg-select-item-indicator"]
                          }
                          size={16}
                          aria-hidden="true"
                        />
                      ) : null}
                      <span className={selectionStyles["csg-select-item-copy"]}>
                        <span className={styles["csg-combobox-label"]}>
                          {option.label}
                        </span>
                        {option.description ? (
                          <span
                            className={
                              selectionStyles["csg-select-item-description"]
                            }
                          >
                            {option.description}
                          </span>
                        ) : null}
                      </span>
                    </div>
                  );
                  return (
                    <Fragment key={option.value}>
                      {option.tooltip ? (
                        <>
                          <ComboboxOptionTooltip
                            content={option.tooltip}
                            disabled={option.disabled}
                            keyboardActive={
                              keyboardHighlight && option.value === activeValue
                            }
                            onEscape={() => changeOpen(false)}
                          >
                            {row}
                          </ComboboxOptionTooltip>
                          <span id={`${optionId}-hint`} hidden>
                            {option.tooltip}
                          </span>
                        </>
                      ) : (
                        row
                      )}
                      {option.separatorAfter && index < filtered.length - 1 ? (
                        <div
                          role="separator"
                          className={classNames(
                            selectionStyles["csg-select-separator"],
                            styles["csg-combobox-separator"],
                          )}
                        />
                      ) : null}
                    </Fragment>
                  );
                })}
              </div>
            ))
          ) : (
            <div className={selectionStyles["csg-select-empty"]} role="status">
              {emptyLabel}
            </div>
          )}
        </div>
        {footer && tabIntoFooter ? (
          <div
            className={styles["csg-combobox-footer"]}
            ref={footerRef}
            onKeyDownCapture={(event) => {
              // Route boundary keys before the popover's focus scope can wrap focus.
              if (event.defaultPrevented || event.key !== "Tab") return;
              const controls = tabTargets(event.currentTarget);
              if (event.shiftKey && event.target === controls[0]) {
                event.stopPropagation();
                event.preventDefault();
                inputRef.current?.focus();
              } else if (!event.shiftKey && event.target === controls.at(-1)) {
                event.stopPropagation();
                leaveWithTab(event);
              }
            }}
          >
            {footer}
          </div>
        ) : (
          footer
        )}
      </PopoverContent>
    </PopoverRoot>
  );
}
