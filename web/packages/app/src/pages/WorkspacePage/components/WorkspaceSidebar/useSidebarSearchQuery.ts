import { useRef, useState, type ChangeEvent, type CompositionEvent } from "react";

export type SidebarSearchInputProps = {
  value: string;
  onChange: (event: ChangeEvent<HTMLInputElement>) => void;
  onCompositionStart: () => void;
  onCompositionEnd: (event: CompositionEvent<HTMLInputElement>) => void;
};

/**
 * Keeps the sidebar search text in a local draft during IME composition and
 * commits it only after the candidate is chosen. Writing every keystroke back
 * into the filtered state re-renders the list mid-composition, which drops the
 * pinyin composition on Windows IMEs.
 */
export function useSidebarSearchQuery(initial = ""): {
  query: string;
  setQuery: (value: string) => void;
  inputProps: SidebarSearchInputProps;
} {
  const [query, setQuery] = useState(initial);
  const [compositionValue, setCompositionValue] = useState<string | null>(null);
  const composing = useRef(false);

  return {
    query,
    setQuery,
    inputProps: {
      value: compositionValue ?? query,
      onChange: (event) => {
        const next = event.currentTarget.value;
        if (composing.current) {
          setCompositionValue(next);
          return;
        }
        setQuery(next);
      },
      onCompositionStart: () => {
        composing.current = true;
        setCompositionValue(query);
      },
      onCompositionEnd: (event) => {
        composing.current = false;
        const next = event.currentTarget.value;
        setCompositionValue(null);
        setQuery(next);
      },
    },
  };
}
