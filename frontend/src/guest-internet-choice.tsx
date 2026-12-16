import type { Host } from "./api";
import type { Translate } from "./i18n";

type PortGroup = NonNullable<Host["capabilities"]["portGroups"]>[number];

export function GuestInternetChoice({ host, vlan, generation, disabled, choose, t }: {
  host: Host;
  vlan: number;
  generation?: string;
  disabled?: boolean;
  choose: (group: PortGroup) => void;
  t: Translate;
}) {
  if (host.status !== "reachable") return null;
  const group = host.capabilities.portGroups?.find(item => item.internetSharing);
  const lan = host.capabilities.portGroups?.find(item => !item.internetSharing && item.vlan === host.capabilities.defaultLANVlan);
  const selected = group && group.vlan === vlan && (!generation || group.generation === generation);
  const issue = host.capabilities.guestInternetIssue;
  const help = group ? t("Brug værtens internetforbindelse. Sæt IPv4 i gæsten til DHCP.",
    "Use the host’s Internet connection. Set IPv4 in the guest to DHCP.") :
    issue === "missing_dependency" ? t("Værten mangler Debian-pakken slirp4netns. Installér den, og start internetdelingen på værten.",
      "The host is missing the Debian package slirp4netns. Install it and start Internet sharing on the host.") :
      t("Værten tilbyder ingen klar NAT-portgruppe. Kontrollér bbh-guest-internet.service, eller vælg en portgruppe med uplink.",
        "The host has no ready NAT port group. Check bbh-guest-internet.service or choose a port group with an uplink.");
  return <div className="guest-internet-choice full">
    <div>
      <strong>{t("Internet til VM’en", "VM Internet access")}</strong>
      <p className="field-note">{help}</p>
      {group && <p className="field-note">{t("NAT giver en privat adresse på 172.30.254.0/24. Andre enheder på dit LAN kan ikke kontakte VM’en direkte.",
        "NAT assigns a private address on 172.30.254.0/24. Other LAN devices cannot reach the VM directly.")}</p>}
      {lan ? <p className="field-note">{lan.name} · VLAN {lan.vlan} · {host.capabilities.defaultLANLinkUp ?
        t("Routerens DHCP", "Router DHCP") : t("LAN-forbindelsen er nede", "LAN link down")}</p> :
        host.capabilities.guestLANUplink && <p className="field-note">{t("For at få en adresse fra routeren skal du først vælge en LAN-uplink under Gæstenetværk.",
        "To get an address from your router, first configure a LAN uplink under Guest networks.")}</p>}
    </div>
    {lan && vlan !== lan.vlan && host.capabilities.defaultLANLinkUp && <button className="secondary" type="button" disabled={disabled}
      onClick={() => choose(lan)}>{t("Brug LAN (routerens DHCP)", "Use LAN (router DHCP)")}</button>}
    {selected ? <span className="status">{t("Internetdeling valgt", "Internet sharing selected")}</span> :
      group && <button className="secondary" type="button" disabled={disabled} onClick={() => choose(group)}>
        {t("Brug internetdeling (NAT)", "Use Internet sharing (NAT)")}
      </button>}
  </div>;
}
