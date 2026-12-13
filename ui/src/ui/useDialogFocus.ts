import { useEffect, useRef, type RefObject } from "react";

// What a keyboard can reach inside a dialog, in page order.
const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

// Where Tab (or Shift+Tab) goes among `count` controls from `index` (-1: focus is outside the dialog). Wraps at both ends.
export function tabTarget(index: number, count: number, backwards: boolean): number {
  if (count === 0) return -1;
  if (index < 0) return backwards ? count - 1 : 0;
  if (backwards) return index === 0 ? count - 1 : index - 1;
  return index === count - 1 ? 0 : index + 1;
}

// A modal dialog keeps the keyboard while it is open: focus moves into it, Tab and Shift+Tab stay inside it, and focus
// goes back to what opened it on close. Escape is left to each dialog. `open` is true while the dialog is shown; a
// dialog mounted only while open passes true. Attach the returned ref to the dialog element.
export function useDialogFocus<T extends HTMLElement>(open: boolean): RefObject<T | null> {
  const ref = useRef<T>(null);
  useEffect(() => {
    const el = ref.current;
    if (!open || !el) return;
    const opener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const items = () => [...el.querySelectorAll<HTMLElement>(FOCUSABLE)];
    if (!el.hasAttribute("tabindex")) el.tabIndex = -1;
    (items()[0] ?? el).focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Tab") return;
      const list = items();
      if (list.length === 0) {
        e.preventDefault();
        el.focus();
        return;
      }
      const at = list.indexOf(document.activeElement as HTMLElement);
      if (at === -1 || (e.shiftKey ? at === 0 : at === list.length - 1)) {
        e.preventDefault();
        list[tabTarget(at, list.length, e.shiftKey)].focus();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("keydown", onKey);
      if (opener?.isConnected) opener.focus();
    };
  }, [open]);
  return ref;
}
