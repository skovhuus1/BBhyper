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

export function PageTabs({ label, items, active, onSelect }: {
  label: string;
  items: { id: string; label: string; icon: string }[];
  active: string;
  onSelect: (id: string) => void;
}) {
  return <div className="platform-context page-tabs" role="tablist" aria-label={label} onKeyDown={event => {
    if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
    event.preventDefault();
    const current = items.findIndex(item => item.id === active);
    const next = event.key === "Home" ? 0 : event.key === "End" ? items.length - 1 :
      (current + (event.key === "ArrowRight" ? 1 : -1) + items.length) % items.length;
    event.currentTarget.querySelectorAll<HTMLButtonElement>("[role=tab]")[next]?.focus();
    onSelect(items[next].id);
  }}>
    {items.map(item => <button key={item.id} id={"tab-" + item.id} type="button" role="tab"
      tabIndex={active === item.id ? 0 : -1} aria-selected={active === item.id} aria-controls={item.id}
      onClick={() => onSelect(item.id)}>
      <span className={"symbol symbol-" + item.icon} aria-hidden="true" />{item.label}
    </button>)}
  </div>;
}

export function PageTabPanel({ id, active, children }: { id: string; active: string; children: ReactNode }) {
  return <div className="page-section-target" id={id} role="tabpanel" aria-labelledby={"tab-" + id}
    hidden={id !== active} tabIndex={0}>{children}</div>;
}
