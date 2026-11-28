// What a settings Row gives its control: the hint's id as aria-describedby, joined to any description the control already
// has. A control that is not one element, or a row with no hint id, is returned as it is. (A .ts file, so a node test can
// render it: the Row component itself is JSX.)
import { cloneElement, isValidElement, type ReactElement, type ReactNode } from "react";

export function describeControl(children: ReactNode, hintId: string | undefined): ReactNode {
  if (!hintId || !isValidElement(children)) return children;
  const el = children as ReactElement<{ "aria-describedby"?: string }>;
  const existing = el.props["aria-describedby"];
  return cloneElement(el, { "aria-describedby": [existing, hintId].filter(Boolean).join(" ") });
}
