import type { ReactNode } from "react";

/** Show only values derived from the current page's inventory or response. */
export function PageSummary({ label, items }: {
  label: string;
  items: { label: string; value: ReactNode; note?: string; icon: string }[];
}) {
  return <dl className="page-summary" aria-label={label}>
    {items.map(item => <div key={item.label} className="surface page-summary-item">
      <dt>{item.label}</dt>
      <dd>{item.value}</dd>
      {item.note && <small>{item.note}</small>}
      <span className={"symbol symbol-" + item.icon} aria-hidden="true" />
    </div>)}
  </dl>;
}
