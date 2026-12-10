import { useState } from "react";
import type { Host } from "./api";
import type { Translate } from "./i18n";

export function ISOStoreField({ host, t, value, disabled, onSelect }: {
  host?: Host; t: Translate; value?: string; disabled?: boolean; onSelect?: (id: string) => void;
}) {
  const stores = host?.capabilities.localIsoStores ?? [];
  const [internalSelection, setInternalSelection] = useState("");
  const selection = value ?? internalSelection;
  if (!stores.length && !selection) return null;
  return <label>{t("Placering af ISO", "ISO location")}
    <select name="iso-storage" value={selection} disabled={disabled}
      onChange={event => (onSelect ?? setInternalSelection)(event.target.value)}>
      <option value="">{t("Værtens ISO-bibliotek", "Host ISO library")}</option>
      {selection && !stores.some(store => store.id === selection) && <option value={selection}>
        {t("Valgt lager utilgængeligt", "Selected datastore unavailable")}
      </option>}
      {stores.map(store => <option key={store.id} value={store.id}>
        {store.name}{store.backing && " · " + (store.backing.disks?.join(", ") || store.backing.device)} · {(store.freeBytes / 2 ** 30).toLocaleString(t("da-DK", "en-GB"), { maximumFractionDigits: 1 })} GiB {t("ledig", "available")}
      </option>)}
    </select>
  </label>;
}
