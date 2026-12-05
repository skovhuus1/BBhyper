import { useId } from "react";
import type { VMNestedVirtualizationStatus } from "./api";
import { nestedVirtualizationErrorText, type Translate } from "./i18n";

export function NestedVirtualizationControl({ status, enabled = false, t }: {
  status?: VMNestedVirtualizationStatus;
  enabled?: boolean;
  t: Translate;
}) {
  const note = useId();
  return <div className="full vm-nested-control">
    <label className="vm-start">
      <input type="checkbox" name="nestedVirtualization" defaultChecked={enabled}
        disabled={status !== "ready" && !enabled} aria-describedby={note} />
      {t("Virtualisering inde i VM’en", "Virtualization inside this VM")}
    </label>
    <small className="field-note" id={note}>{status === "ready" ?
      t("Giver VM’en adgang til CPU’ens virtualiseringsfunktioner ved næste opstart.",
        "Exposes CPU virtualization features to the VM at its next start.") :
      nestedVirtualizationErrorText(status ? "vm_nested_" + status : "vm_nested_unavailable", t)}</small>
  </div>;
}
