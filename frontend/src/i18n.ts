import { RequestError } from "./api";

export type Language = "da" | "en";
export type Translate = (da: string, en: string) => string;

export function errorText(error: unknown, t: Translate) {
  const code = error instanceof RequestError ? error.code : "";
  switch (code) {
    case "invalid_credentials": return t("Adgangen blev afvist. Kontrollér oplysningerne.", "Access was rejected. Check your credentials.");
    case "invalid_account": return t("Angiv en gyldig e-mail og en adgangskode på mindst 12 tegn.", "Enter a valid email address and a password of at least 12 characters.");
    case "provider_tls": return t("Serverens TLS-certifikat kunne ikke valideres.", "The server TLS certificate could not be verified.");
    case "provider_permissions": return t("Serveren afviste API-tokenet eller dets rettigheder.", "The server rejected the API token or its privileges.");
    case "invalid_provider": return t("Kontrollér adresse, type, token og eventuelt TLS-certifikat.", "Check the address, type, token and optional TLS certificate.");
    case "provider_exists": return t("Denne server er allerede registreret.", "This server is already registered.");
    case "provider_timeout": return t("Serveren svarede ikke inden tidsgrænsen.", "The server did not respond before the deadline.");
    case "rate_limited": return t("For mange forsøg. Prøv igen om et minut.", "Too many attempts. Try again in a minute.");
    case "setup_complete": return t("Administratoren er allerede oprettet.", "The administrator already exists.");
    case "permission_denied": return t("Din rolle har ikke den nødvendige adgang.", "Your role lacks the required permission.");
    case "authentication_required": return t("Sessionen er udløbet. Log ind igen.", "Your session expired. Sign in again.");
    default: return t("Handlingens resultat kunne ikke hentes. Kontrollér forbindelsen.", "The request could not be completed. Check the connection.");
  }
}
