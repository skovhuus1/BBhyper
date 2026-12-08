import { useState, type ReactNode } from "react";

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

export function PageSections({ label, items, initial }: {
  label: string; items: { id: string; label: string; icon?: string }[]; initial?: string;
}) {
  const [selected, setSelected] = useState(initial ?? "");
  if (items.length < 2) return null;
  return <nav className="platform-context page-sections" aria-label={label}>
    {items.map(item => <a key={item.id} href={"#" + item.id}
      aria-current={selected === item.id ? "location" : undefined} onClick={event => {
        const panel = document.getElementById(item.id);
        if (!panel) return;
        event.preventDefault();
        panel.scrollIntoView({ block: "start" });
        panel.focus({ preventScroll: true });
        setSelected(item.id);
      }}>{item.icon && <span className={"symbol symbol-" + item.icon} aria-hidden="true" />}{item.label}</a>)}
  </nav>;
}
