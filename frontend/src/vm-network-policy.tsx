import { useState, type FormEvent } from "react";
import { api, RequestError, type Resource, type VMEditJob, type VMGuestPolicy, type VMGuestRule } from "./api";
import { errorText, type Translate } from "./i18n";

type Request = { id: string; revision: string; slot?: number; guestPolicy: VMGuestPolicy };
const maxAddresses = 16;
const maxRules = 12;

export function VMNetworkPolicy({ id, vm, slot, policy, prioritySupported, csrf, t, mutable, onQueued, onClose }: {
  prioritySupported: boolean;
  id: string; vm: Resource; slot: number; policy?: VMGuestPolicy; csrf: string; t: Translate;
  mutable: boolean; onQueued: (id: string) => void; onClose: () => void;
}) {
  const [revision] = useState(vm.configurationRevision);
  const [priority, setPriority] = useState<VMGuestPolicy["priority"]>(policy?.priority);
  const [addresses, setAddresses] = useState(policy?.allowedIPs.join("\n") ?? "");
  const [rules, setRules] = useState(() => (policy?.rules ?? []).map((rule, id) => ({ rule, id })));
  const [nextRule, setNextRule] = useState(rules.length);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [retry, setRetry] = useState<Request>();
  const available = mutable && revision === vm.configurationRevision;

  function updateRule(id: number, patch: Partial<VMGuestRule>) {
    setRules(items => items.map(item => item.id === id ? { id, rule: { ...item.rule, ...patch } } : item));
  }

  function moveRule(index: number, offset: number) {
    setRules(items => {
      const reordered = items.slice();
      const [moved] = reordered.splice(index, 1);
      reordered.splice(index + offset, 0, moved);
      return reordered;
    });
  }

  async function send(input: Request) {
    if (busy) return;
    setBusy(true);
    setFailure(null);
    try {
      const job = await api<VMEditJob>(`/hosts/${vm.hostId}/vms/${vm.externalId}/network-policy`, "PATCH", input, csrf);
      onQueued(job.id);
      onClose();
    } catch (error) {
      setFailure(error);
      setRetry(!(error instanceof RequestError) || error.status >= 500 ? input : undefined);
    } finally {
      setBusy(false);
    }
  }

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!available || !revision || busy || retry) return;
    const allowedIPs = addresses.trim().split(/[\s,]+/).filter(Boolean);
    if (allowedIPs.length > maxAddresses || new Set(allowedIPs).size !== allowedIPs.length) {
      setFailure(new RequestError(400, "invalid_vm_guest_policy"));
      return;
    }
    void send({ id: crypto.randomUUID(), revision, slot: slot || undefined, guestPolicy: { allowedIPs, priority, rules: rules.map(({rule}) => ({
      ...rule, peer: rule.peer?.trim() || undefined,
    })) } });
  }

  return <form id={id} className="vm-network-policy-form" onSubmit={save} aria-labelledby={id + "-title"}>
    <h4 id={id + "-title"}>{t("Trafikpolitik for", "Traffic policy for")} VIF #{slot}</h4>
    {!available && <p className="error" role="alert">{t("Værtens forbindelse eller VM’ens tilstand er ændret. Åbn redigeringen igen.",
      "The host connection or VM state has changed. Open the editor again.")}</p>}
    <fieldset disabled={busy || !!retry || !available}>
      {prioritySupported && <>
        <label>{t("Udgående prioritet", "Outbound priority")}
          <select value={priority ?? ""} onChange={event => setPriority(event.target.value === "high" ? "high" : event.target.value === "low" ? "low" : undefined)}>
            <option value="">{t("Standard", "Default")}</option>
            <option value="high">{t("Høj", "High")}</option>
            <option value="low">{t("Lav", "Low")}</option>
          </select>
        </label>
        <p className="field-note">{t("Gælder ved kø på værten, når udgangen bruger Linux-prioritetskøer. Hastighedsgrænsen gælder fortsat.", "Applies under contention on host outputs with Linux priority queues. The rate limit still applies.")}</p>
      </>}
      <label>{t("Tilladte kilde-IP’er", "Allowed source IPs")}
        <textarea value={addresses} onChange={event => setAddresses(event.target.value)} rows={3} autoFocus
          maxLength={1024} aria-describedby="vif-source-address-note" spellCheck={false} />
      </label>
      <p className="field-note" id="vif-source-address-note">{t(
        "Skriv op til 16 IPv4- eller IPv6-adresser. En tom liste tillader alle kildeadresser.",
        "Enter up to 16 IPv4 or IPv6 addresses. An empty list allows all source addresses.")}</p>
      <h5>{t("Trafikregler", "Traffic rules")}</h5>
      <p className="field-note">{t("Den første regel, der passer, gælder. Øvrig IP-trafik er tilladt.",
        "The first matching rule applies. Other IP traffic is allowed.")}</p>
      <ol className="vm-network-rules">
        {rules.map(({id, rule}, index) => <li key={id}>
          <label>{t("Retning", "Direction")}<select value={rule.direction}
            onChange={event => updateRule(id, { direction: event.target.value as VMGuestRule["direction"] })}>
            <option value="in">{t("Indgående", "Inbound")}</option><option value="out">{t("Udgående", "Outbound")}</option>
          </select></label>
          <label>{t("Handling", "Action")}<select value={rule.action}
            onChange={event => updateRule(id, { action: event.target.value as VMGuestRule["action"] })}>
            <option value="allow">{t("Tillad", "Allow")}</option><option value="drop">{t("Blokér", "Block")}</option>
          </select></label>
          <label>{t("Protokol", "Protocol")}<select value={rule.protocol}
            onChange={event => updateRule(id, { protocol: event.target.value as VMGuestRule["protocol"], port: undefined })}>
            <option value="any">{t("Al IP-trafik", "Any IP traffic")}</option><option value="tcp">TCP</option><option value="udp">UDP</option>
          </select></label>
          <label>{t("Modpart (CIDR)", "Peer (CIDR)")}<input value={rule.peer ?? ""}
            onChange={event => updateRule(id, { peer: event.target.value })} maxLength={51}
            placeholder={t("Alle", "Any")} spellCheck={false} /></label>
          <label>{t("Destinationsport", "Destination port")}<input type="number" min={1} max={65535}
            disabled={rule.protocol === "any"} value={rule.port ?? ""} placeholder={t("Alle", "Any")}
            onChange={event => updateRule(id, { port: event.target.value === "" ? undefined : Number(event.target.value) })} /></label>
          <div className="form-actions">
            <button type="button" className="secondary" disabled={index === 0} onClick={() => moveRule(index, -1)}>{t("Flyt op", "Move up")}</button>
            <button type="button" className="secondary" disabled={index === rules.length - 1} onClick={() => moveRule(index, 1)}>{t("Flyt ned", "Move down")}</button>
            <button type="button" className="secondary" onClick={() => setRules(items => items.filter(item => item.id !== id))}>{t("Fjern", "Remove")}</button>
          </div>
        </li>)}
      </ol>
      <button type="button" className="secondary" disabled={rules.length >= maxRules} onClick={() => {
        setRules(items => [...items, { id: nextRule, rule: { direction: "in", action: "drop", protocol: "tcp" } }]);
        setNextRule(nextRule + 1);
      }}>{t("Tilføj regel", "Add rule")}</button>
    </fieldset>
    {failure != null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    <div className="form-actions">
      {retry ?
        <button type="button" className="primary" disabled={busy} onClick={() => void send(retry)}>{t("Prøv igen", "Retry")}</button> :
        <button type="submit" className="primary" disabled={busy || !available}>{t("Gem politik", "Save policy")}</button>}
      <button type="button" className="secondary" disabled={busy} onClick={onClose}>{t("Annullér", "Cancel")}</button>
    </div>
  </form>;
}
