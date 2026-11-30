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
    default: return t("Handlingens resultat kunne ikke hentes. Kontrollér forbindelsen.", "The request could not be completed. Check the connection.");
  }
}
