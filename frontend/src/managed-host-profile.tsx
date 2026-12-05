import { useEffect, useState, type FormEvent } from "react";
import { api } from "./api";
import { errorText, type Translate } from "./i18n";

type Placement = {
  datacenterId: string;
  datacenter: string;
  clusterId?: string;
  cluster?: string;
};

export type ManagedJoinStatus = {
  launchId: string;
  name: string;
  expiresAt: string;
  hostId?: string;
  enrolledAt?: string;
  hostStatus?: string;
};

export function ManagedHostProfile({ launch, csrf, t, onIssued }: {
  launch: string; csrf?: string; t: Translate; onIssued: () => void;
}) {
  const [placements, setPlacements] = useState<Placement[]>();
  const [datacenter, setDatacenter] = useState("");
  const [failure, setFailure] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    const request = new AbortController();
    void api<Placement[]>("/nodes/bmc/placements", "GET", undefined, undefined, { signal: request.signal })
      .then(items => { if (!request.signal.aborted) setPlacements(items ?? []); })
      .catch(error => { if (!request.signal.aborted) setFailure(error); });
    return () => request.abort();
  }, []);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!csrf || busy || !datacenter) return;
    const input = Object.fromEntries(new FormData(event.currentTarget));
    setBusy(true);
    setFailure(null);
    try {
      const profile = await api<object>("/nodes/bmc/launches/" + launch + "/profile", "POST", input, csrf);
      const href = URL.createObjectURL(new Blob([JSON.stringify(profile, null, 2)], { type: "application/json" }));
      const link = document.createElement("a");
      link.href = href;
      link.download = "bbhyper-management-join.json";
      document.body.append(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(href), 1000);
      onIssued();
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  const datacenters = new Map(placements?.map(place => [place.datacenterId, place.datacenter]));
  const clusters = placements?.filter(place => place.datacenterId === datacenter && place.clusterId);
  return <form className="bmc-launch-form bmc-check" onSubmit={submit} aria-busy={busy}>
    <p>{t("Brug den samme management-IPv4 i installationsguiden. En ny profil erstatter den tidligere profil til denne opstart.",
      "Use the same management IPv4 address in the installer. Downloading a new profile replaces the prior profile for this startup.")}</p>
    <div className="fields">
      <label>{t("Værtsnavn", "Host name")}<input name="name" required maxLength={160} disabled={busy} /></label>
      <label>{t("Management-IPv4", "Management IPv4 address")}
        <input name="address" required maxLength={15} inputMode="decimal" placeholder="192.0.2.10" disabled={busy} />
      </label>
      <label>{t("Datacenter", "Datacenter")}
        <select name="datacenterId" required value={datacenter} onChange={event => setDatacenter(event.target.value)} disabled={busy || !placements}>
          <option value="">{t("Vælg datacenter", "Select datacenter")}</option>
          {[...datacenters].map(([id, name]) => <option value={id} key={id}>{name}</option>)}
        </select>
      </label>
      <label>{t("Klynge", "Cluster")}
        <select key={datacenter} name="clusterId" disabled={busy || !datacenter}>
          <option value="">{t("Uden klynge", "Standalone")}</option>
          {clusters?.map(place => <option value={place.clusterId} key={place.clusterId}>{place.cluster}</option>)}
        </select>
      </label>
    </div>
    <button type="submit" className="primary" disabled={!csrf || !datacenter || busy}>
      {busy ? t("Klargør profil…", "Preparing profile…") : t("Hent værtsprofil", "Download host profile")}
    </button>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
  </form>;
}
