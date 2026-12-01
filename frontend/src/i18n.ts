import { RequestError } from "./api";

export type Language = "da" | "en";
export type Translate = (da: string, en: string) => string;

export function errorText(error: unknown, t: Translate) {
  const code = error instanceof RequestError ? error.code : "";
  switch (code) {
    case "invalid_credentials": return t("Adgangen blev afvist. Kontrollér oplysningerne.", "Access was rejected. Check your credentials.");
    case "invalid_account": return t("Angiv en gyldig e-mail og en adgangskode på mindst 12 tegn.", "Enter a valid email address and a password of at least 12 characters.");
    case "host_tls": return t("Værtens TLS-certifikat kunne ikke valideres mod HTTPS-adressen.", "The host TLS certificate did not verify for this HTTPS address.");
    case "host_token": return t("Værtsagenten afviste tokenet. Kontrollér forbindelsesoplysningerne.", "The host agent rejected the token. Check the connection details.");
    case "invalid_host": return t("Kontrollér værtsnavn, HTTPS-adresse, token og TLS-certifikat.", "Check the host name, HTTPS address, token and TLS certificate.");
    case "host_exists": return t("Denne BBhyper-vært er allerede tilsluttet.", "This BBhyper host is already connected.");
    case "host_identity": return t("Forbindelsen svarede med en anden værtsidentitet.", "The connection returned a different host identity.");
    case "host_protocol": return t("Værtsagentens inventar kunne ikke læses. Kontrollér agentens version.", "The host agent returned an unsupported inventory. Check the agent version.");
    case "host_timeout": return t("Værtsagenten svarede ikke inden tidsgrænsen.", "The host agent did not respond before the deadline.");
    case "local_agent_unavailable": return t("Den lokale værtsagent starter. Prøv opsætningen igen, når den er klar.", "The local host agent is starting. Retry setup when it is ready.");
    case "rate_limited": return t("For mange forsøg. Prøv igen om et minut.", "Too many attempts. Try again in a minute.");
    case "setup_complete": return t("Administratoren er allerede oprettet.", "The administrator already exists.");
    case "permission_denied": return t("Din rolle har ikke den nødvendige adgang.", "Your role lacks the required permission.");
    case "authentication_required": return t("Sessionen er udløbet. Log ind igen.", "Your session expired. Sign in again.");
    case "invalid_vm": return t("Kontrollér VM-navn, CPU, RAM, disk og ISO.", "Check the VM name, CPU, RAM, disk and ISO.");
    case "vm_job_conflict":
    case "vm_definition_conflict": return t("Dette VM-id bruges allerede af en anden definition.", "This VM ID already belongs to a different definition.");
    case "host_not_found": return t("Den valgte vært blev ikke fundet.", "The selected host was not found.");
    case "host_unavailable": return t("Værtsagenten kunne ikke bekræfte handlingens resultat.", "The host agent could not confirm the result.");
    case "host_busy": return t("Værten behandler en anden opgave.", "The host is processing another job.");
    case "compute_unavailable": return t("Den valgte vært understøtter ikke VM-oprettelse endnu.", "The selected host does not support VM creation yet.");
    case "vm_capacity": return t("VM’ens CPU eller RAM overstiger værtens kapacitet.", "The requested CPU or RAM exceeds the host capacity.");
    case "vm_iso_missing": return t("ISO’en er ikke længere tilgængelig på værten.", "The ISO is no longer available on the host.");
    case "vm_network_missing": return t("Den valgte portgruppe findes ikke længere på værten.", "The selected port group is no longer defined on the host.");
    case "vm_network_unavailable": return t("Gæstenetværket er midlertidigt utilgængeligt på værten.", "Guest networking is temporarily unavailable on the host.");
    case "invalid_port_group": return t("Kontrollér portgruppens navn og VLAN. Brug VLAN 2–4094.", "Check the port group name and VLAN. Use VLAN 2–4094.");
    case "port_group_exists": return t("VLAN’et er allerede i brug på værten.", "The VLAN is already in use on the host.");
    case "port_group_in_use": return t("Portgruppen bruges af en VM-definition eller switchport.", "A VM definition or switch port uses this port group.");
    case "port_group_plan_changed": return t("Portgruppen er ændret. Vælg den igen for at fortsætte.", "The port group has changed. Select it again to continue.");
    case "port_group_name_unchanged": return t("Indtast et nyt navn til portgruppen.", "Enter a new name for the port group.");
    case "port_group_switch_conflict": return t("Værtens lokale switch har en konfliktende konfiguration.", "The host's local switch configuration conflicts with this change.");
    case "port_group_preview_required": return t("Forhåndsvis ændringen igen før oprettelse.", "Preview the change again before creating it.");
    case "network_job_conflict": return t("Opgavens id er allerede i brug.", "The job identifier is already in use.");
    case "network_apply_unconfirmed": return t("Ændringen kunne ikke bekræftes. Kontrollér værtens portgrupper.", "The change could not be confirmed. Check the host's port groups.");
    case "invalid_installation": return t("Kontrollér VM’ens ISO, og bekræft at installationen er færdig.", "Check the VM’s ISO and confirm the installation is complete.");
    case "vm_not_found": return t("VM’en blev ikke fundet på værten.", "The VM was not found on the host.");
    case "vm_iso_changed": return t("VM’ens installationsmedie er ændret. Opdatér inventaret.", "The VM’s installation medium has changed. Refresh the inventory.");
    case "vm_iso_locked": return t("Gæsten har låst DVD-drevet. Frigiv drevet i gæsten, og prøv igen.", "The guest has locked the DVD drive. Release it in the guest and retry.");
    case "vm_iso_pin_unavailable": return t("Værten kunne ikke bekræfte bevaring af ISO’en. Kontrollér lageret.", "The host could not confirm that the ISO can be kept. Check storage.");
    case "vm_autoinstall_pending": return t("Ubuntu-installationen har endnu ingen bekræftelse fra den installerede gæst.", "Ubuntu installation has no confirmation from the installed guest yet.");
    case "vm_autoinstall_profile": return t("Kontrollér Ubuntu-profilen. Angiv en adgangskode på mindst 12 tegn eller en offentlig SSH-nøgle.", "Check the Ubuntu profile. Provide a password of at least 12 characters or a public SSH key.");
    case "vm_autoinstall_unavailable": return t("Den valgte vært understøtter ikke Ubuntu Autoinstall.", "The selected host does not support Ubuntu Autoinstall.");
    case "vm_autoinstall_failed": return t("Ubuntu-installeren meldte fejl.", "The Ubuntu installer reported an error.");
    case "vm_autoinstall_verification": return t("Den installerede gæst kunne ikke bekræfte den valgte profil.", "The installed guest could not verify the selected profile.");
    case "vm_autoinstall_interrupted": return t("Ubuntu-installationen blev afbrudt. Gæstens systemdisk er bevaret.", "Ubuntu installation was interrupted. The guest disk was retained.");
    case "vm_autoinstall_timeout": return t("Tidsgrænsen udløb, før den installerede gæst sendte sin kvittering.", "The deadline expired before the installed guest sent its receipt.");
    case "kvm_unavailable": return t("KVM er ikke tilgængelig på den valgte vært.", "KVM is unavailable on the selected host.");
    case "vm_start_failed": return t("VM’en blev oprettet, men værten kunne ikke starte den.", "The VM was created, but the host could not start it.");
    case "vm_result_unknown": return t("Værten kunne ikke bekræfte VM’ens tilstand. Kontrollér inventaret.", "The host could not verify the VM state. Check inventory.");
    case "invalid_iso": return t("Kontrollér ISO-filnavn, SHA256 og antallet af filer.", "Check the ISO filename, SHA256 and number of files.");
    case "invalid_iso_source": return t("Angiv en gyldig HTTPS-adresse til installationsmediet.", "Enter a valid HTTPS address for the installation media.");
    case "iso_source_blocked": return t("Adressen peger på et netværk uden adgang for offentlige ISO-kilder.", "The address points to a network that is unavailable to public ISO sources.");
    case "iso_storage_unavailable": return t("ISO-lageret er utilgængeligt på værten.", "ISO storage is unavailable on the host.");
    case "iso_disk_space": return t("Værten har for lidt fri plads på ISO-lageret.", "The host has insufficient free space on the ISO storage.");
    case "iso_format": return t("Den hentede fil blev afvist som ISO-medie.", "The downloaded file was rejected as ISO media.");
    case "iso_checksum": return t("ISO’en stemmer ikke med den oplyste SHA256.", "The ISO does not match the supplied SHA256.");
    case "iso_conflict": return t("Filnavnet eller opgave-id’et er allerede i brug. Den eksisterende fil er bevaret.", "The filename or job ID is already in use. The existing file is preserved.");
    case "iso_source_denied": return t("Downloadkilden afviste adgang.", "The download source denied access.");
    case "iso_source_missing": return t("Installationsmediet findes ikke længere på downloadadressen.", "The installation media is no longer available at the download address.");
    case "iso_source_unavailable": return t("Downloadkilden svarer ikke. Kontrollér adressen.", "The download source did not respond. Check the address.");
    case "iso_source_response": return t("Downloadkilden returnerede et ugyldigt filrespons.", "The download source returned an invalid file response.");
    case "iso_transfer_interrupted": return t("ISO-overførslen blev afbrudt.", "The ISO transfer was interrupted.");
    case "catalog_image_missing": return t("Mediet er ikke tilgængeligt i kataloget. Opdatér visningen og vælg igen.", "The image is unavailable in the catalog. Refresh and choose again.");
    default: return t("Handlingens resultat kunne ikke hentes. Kontrollér forbindelsen.", "The request could not be completed. Check the connection.");
  }
}
