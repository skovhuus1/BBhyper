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
  const selected = (item: PortGroup) => item.vlan === vlan && (!generation || item.generation === generation);
  const title = host.capabilities.defaultLANUntagged || !lan ?
    t("Utagget LAN (routerens DHCP)", "Untagged LAN (router DHCP)") : t("LAN (routerens DHCP)", "LAN (router DHCP)");
  return <div className="guest-internet-choice full">
    <strong>{t("Internet til VM’en", "VM Internet access")}</strong>
    <div className="guest-network-options">
      <button type="button" className="secondary" aria-pressed={!!lan && selected(lan)}
        aria-label={title} disabled={!lan || disabled} onClick={() => lan && choose(lan)}>
        <strong>{title}</strong>
        <span>{lan ? (selected(lan) ? t("Valgt · Standard", "Selected · Default") : t("Standard", "Default")) :
          t("Kræver opsætning", "Setup required")}</span>
        <small>{!lan ? t("Vælg en forbindelse under Gæstenetværk → Fysiske uplinks.", "Set up a connection under Guest networks → Physical uplinks.") :
          host.capabilities.defaultLANLinkUp ? t("Få en IP fra din router på samme net som dine andre enheder.", "Get an IP from your router on the same network as your other devices.") :
          t("LAN-forbindelsen er nede.", "The LAN connection is down.")}</small>
      </button>
      {group ? <button type="button" className="secondary" disabled={disabled} aria-pressed={selected(group)}
        aria-label={t("Brug internetdeling (NAT)", "Use Internet sharing (NAT)")} onClick={() => choose(group)}>
        <strong>{t("Internetdeling (NAT)", "Internet sharing (NAT)")}</strong>
        <span>{selected(group) ? t("Internetdeling valgt", "Internet sharing selected") : "172.30.254.0/24"}</span>
        <small>{t("Brug værtens internetforbindelse. Sæt IPv4 i gæsten til DHCP.", "Use the host’s Internet connection. Set IPv4 in the guest to DHCP.")}</small>
      </button> : <p className="field-note">{host.capabilities.guestInternetIssue === "missing_dependency" ?
        t("Værten mangler Debian-pakken slirp4netns. Installér den, og start internetdelingen på værten.",
          "The host is missing the Debian package slirp4netns. Install it and start Internet sharing on the host.") :
        t("Internetdeling (NAT) er ikke klar.", "Internet sharing (NAT) is not ready.")}</p>}
    </div>
  </div>;
}
